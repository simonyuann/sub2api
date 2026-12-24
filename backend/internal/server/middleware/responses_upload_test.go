package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	util "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

type labCountReader struct {
	io.ReadCloser
	count *atomic.Int64
}

func (r labCountReader) Read(p []byte) (int, error) {
	n, e := r.ReadCloser.Read(p)
	r.count.Add(int64(n))
	return n, e
}

// Fail an actual body read after several verified blocks have reached the gateway.
type labReadTimeout struct {
	io.ReadCloser
	remaining int
}

func (r *labReadTimeout) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, os.ErrDeadlineExceeded
	}
	n, err := r.ReadCloser.Read(p[:min(len(p), r.remaining)])
	r.remaining -= n
	return n, err
}
func uploadTestRouter(s *ResponsesUpload, latency time.Duration, handlers ...gin.HandlerFunc) (*gin.Engine, *atomic.Int64) {
	r := gin.New()
	r.Use(handlers...)
	var calls atomic.Int64
	var failures sync.Map
	var received [4]atomic.Int64
	r.Use(RequestBodyLimit(s.maxBody, util.NewBodyMemoryBudget(384<<20)), func(c *gin.Context) {
		id := int64(1)
		switch c.GetHeader("Authorization") {
		case "Bearer alpha":
		case "Bearer beta":
			id = 2
		case "Bearer fault":
			id = 3
		default:
			c.AbortWithStatus(401)
			return
		}
		c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: id})
		c.Request.Body = labCountReader{c.Request.Body, &received[id]}
		if id == 3 {
			if c.Request.Method == "PUT" && c.Param("index") == "all" {
				c.Request.Body = &labReadTimeout{c.Request.Body, 2 << 20}
			} else if c.Request.URL.Path == "/v1/responses" && c.GetHeader("Content-Type") != uploadType {
				_, already := failures.LoadOrStore(c.GetHeader("X-Lab-Trial"), true)
				if !already {
					io.CopyN(io.Discard, c.Request.Body, 2<<20)
					received[id].Swap(0)
					c.AbortWithStatus(408)
					return
				}
			}
		}
	})
	r.POST(uploadPath, s.Plan)
	r.PUT(uploadPath+"/:ticket/:index", s.Put)
	r.POST("/v1/responses", s.Expand, func(c *gin.Context) {
		b, err := util.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil || !json.Valid(b) {
			c.AbortWithStatus(400)
			return
		}
		sum := sha256.Sum256(b)
		calls.Add(1)
		key, _ := GetAPIKeyFromContext(c)
		c.Header("X-Lab-Upload-Bytes", strconv.FormatInt(received[key.ID].Swap(0), 10))
		c.Header("X-Lab-Sha256", hex.EncodeToString(sum[:]))
		c.Header("Content-Type", "text/event-stream")
		c.Writer.WriteHeaderNow()
		c.Writer.Flush()
		fmt.Fprint(c.Writer, ": keepalive\n\n")
		c.Writer.Flush()
		time.Sleep(latency)
		fmt.Fprint(c.Writer, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
		c.Writer.Flush()
	})
	return r, &calls
}
func TestResponsesUploadAccounting(t *testing.T) {
	r, _ := uploadTestRouter(NewResponsesUpload(64<<20), 0, Logger())
	input := []byte(`{"input":"` + strings.Repeat("a", 2*uploadBlock) + `"}`)
	send := func(method, path, typ, enc string, b []byte) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(method, path, bytes.NewReader(b))
		q.ContentLength = -1
		q.Header.Set("Authorization", "Bearer alpha")
		q.Header.Set("Content-Type", typ)
		q.Header.Set("Content-Encoding", enc)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code >= 300 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w
	}
	before := util.ResponsesUploadTotals()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	compressed := enc.EncodeAll(input, nil)
	send("POST", "/v1/responses", "application/json", "", input)
	send("POST", "/v1/responses", "application/json", "zstd", compressed)
	expected := before
	expected.Wire += int64(len(input) + len(compressed))
	expected.Decoded += int64(2 * len(input))
	expected.Requests += 2
	expected.Compressed++
	if got := util.ResponsesUploadTotals(); got != expected {
		t.Fatalf("direct uploads: got %+v, want %+v", got, expected)
	}
	manifest, _ := json.Marshal(uploadManifest{Size: len(input), Hash: hashBlock(input),
		Blocks: []string{hashBlock(input[:uploadBlock]), hashBlock(input[uploadBlock : 2*uploadBlock]), hashBlock(input[2*uploadBlock:])}})
	for i := 0; i < 2; i++ {
		w := send("POST", uploadPath, "application/json", "", manifest)
		var plan struct{ Ticket string }
		if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			send("PUT", uploadPath+"/"+plan.Ticket+"/all", "application/octet-stream", "", input)
		}
		w = send("POST", "/v1/responses", uploadType, "", []byte(plan.Ticket))
		wire, err := strconv.ParseInt(w.Header().Get("X-Lab-Upload-Bytes"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		expected.Wire += wire
		expected.Decoded += int64(len(input))
		expected.Requests++
		expected.Staged++
		if got := util.ResponsesUploadTotals(); got != expected {
			t.Fatalf("blocks trial %d: got %+v, want %+v", i, got, expected)
		}
	}
}

func TestResponsesUploadIsolationRecoveryAndReplay(t *testing.T) {
	s := NewResponsesUpload(64 << 20)
	r, calls := uploadTestRouter(s, 0)
	req := func(method, path, auth, typ, enc string, body []byte) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, bytes.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+auth)
		q.Header.Set("Content-Type", typ)
		if enc != "" {
			q.Header.Set("Content-Encoding", enc)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}
	input := []byte(`{"input":"` + strings.Repeat("x", 2*uploadBlock) + `"}`)
	getPlan := func(auth string) (string, []int) {
		m := uploadManifest{Size: len(input), Hash: hashBlock(input)}
		for pos := 0; pos < len(input); pos += uploadBlock {
			m.Blocks = append(m.Blocks, hashBlock(input[pos:min(pos+uploadBlock, len(input))]))
		}
		raw, _ := json.Marshal(m)
		w := req("POST", uploadPath, auth, "application/json", "", raw)
		var p struct {
			Ticket  string
			Missing []int
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return p.Ticket, p.Missing
	}
	ticket, missing := getPlan("alpha")
	if len(missing) != 3 {
		t.Fatal(missing)
	}
	put := func(tok string, i int, auth, enc string, b []byte) int {
		return req("PUT", uploadPath+"/"+tok+"/"+strconv.Itoa(i), auth, "application/octet-stream", enc, b).Code
	}
	if got := put(ticket, 0, "beta", "", input[:uploadBlock]); got != 404 {
		t.Fatal(got)
	}
	if got := put(ticket, 0, "alpha", "", input[:512]); got != 422 {
		t.Fatal(got)
	}
	enc, _ := zstd.NewWriter(nil)
	defer enc.Close()
	for _, i := range missing {
		start := i * uploadBlock
		b := input[start:min(start+uploadBlock, len(input))]
		for j := 0; j < 2; j++ {
			if got := put(ticket, i, "alpha", "zstd", enc.EncodeAll(b, nil)); got != 204 {
				t.Fatal(got)
			}
		}
	}
	commit := func(auth, tok string) *httptest.ResponseRecorder {
		return req("POST", "/v1/responses", auth, uploadType, "", []byte(tok))
	}
	if got := commit("beta", ticket).Code; got != 409 {
		t.Fatal(got)
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Go(func() { codes <- commit("alpha", ticket).Code })
	}
	wg.Wait()
	close(codes)
	succeeded := 0
	for code := range codes {
		if code == 200 {
			succeeded++
		} else if code != 409 {
			t.Fatal(code)
		}
	}
	if succeeded != 1 || calls.Load() != 1 {
		t.Fatal(succeeded, calls.Load())
	}
	warm, missing := getPlan("alpha")
	if len(missing) != 0 {
		t.Fatal(missing)
	}
	if w := commit("alpha", warm); w.Header().Get("X-Lab-Sha256") != hashBlock(input) {
		t.Fatal("reassembled payload differs")
	}
	_, missing = getPlan("beta")
	if len(missing) != 3 {
		t.Fatal("cross-key cache hit")
	}
	s.mu.Lock()
	for k, b := range s.blocks {
		b.until = time.Now().Add(-time.Minute)
		s.blocks[k] = b
	}
	s.mu.Unlock()
	s.expire()
	_, missing = getPlan("alpha")
	if len(missing) != 3 {
		t.Fatal("expired blocks present")
	}
}

// Set AIHUB_UPLOAD_LAB=1 to serve only synthetic authenticated requests on a random loopback port.
func TestResponsesUploadLab(t *testing.T) {
	if os.Getenv("AIHUB_UPLOAD_LAB") != "1" {
		t.Skip("manual WAN benchmark")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cache := NewResponsesUpload(256 << 20)
	latency := 4670 * time.Millisecond
	if os.Getenv("AIHUB_RESPONSES_UPLOAD_V2") == "1" {
		cache.EnableContentBlocks()
		latency = 0
	}
	r, _ := uploadTestRouter(cache, latency)
	fmt.Printf("LAB_ADDR=%s\n", l.Addr())
	srv := http.Server{Handler: r, ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 60 * time.Second}
	time.AfterFunc(15*time.Minute, func() { srv.Close() })
	if err := srv.Serve(l); err != http.ErrServerClosed {
		t.Fatal(err)
	}
}

func TestResponsesUploadCacheBoundaries(t *testing.T) {
	cache := NewResponsesUpload(64 << 20)
	defer func() {
		if cache.timer != nil {
			cache.timer.Stop()
		}
	}()
	// Simulate existing usage without allocating gigabytes of test data.
	cache.total = (2 << 30) - 1
	k := blockKey{owner: 1, id: "last"}
	if !cache.store(k, []byte{1}) || !cache.store(k, []byte{1}) {
		t.Fatal("the last byte and a duplicate must fit")
	}
	if cache.store(blockKey{owner: 2, id: "extra"}, []byte{2}) || cache.total != 2<<30 {
		t.Fatal("the 2 GiB limit must apply across keys")
	}
	cache.total = 1 << 30
	cache.perKey[1] = (512 << 20) - 1
	if !cache.store(blockKey{owner: 1, id: "end"}, []byte{2}) ||
		cache.store(blockKey{owner: 1, id: "overflow"}, []byte{3}) ||
		!cache.store(blockKey{owner: 2, id: "other"}, []byte{3}) {
		t.Fatal("the 512 MiB limit must apply independently to each key")
	}
	for i := len(cache.blocks); i < 4095; i++ {
		cache.blocks[blockKey{owner: 3, id: strconv.Itoa(i)}] = storedBlock{}
	}
	if !cache.store(blockKey{owner: 2, id: "4096"}, []byte{4}) ||
		cache.store(blockKey{owner: 2, id: "4097"}, []byte{5}) {
		t.Fatal("the block limit must remain 4096")
	}
}

func TestResponsesUploadContentBlocks(t *testing.T) {
	cache := NewResponsesUpload(64 << 20)
	r, calls := uploadTestRouter(cache, 0)
	send := func(method, path, key, typ string, b []byte, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", typ)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != expected {
			t.Fatalf("%s %s: want %d, got %d", method, path, expected, w.Code)
		}
		return w
	}
	first := []byte(`{"input":"` + strings.Repeat("x", 300000))
	middle := bytes.Repeat([]byte("y"), 900000)
	last := []byte(strings.Repeat("z", 920000) + `"}`)
	input := bytes.Join([][]byte{first, middle, middle, last}, nil)
	m := uploadManifest{Size: len(input), Hash: hashBlock(input),
		Lengths: []int{len(first), len(middle), len(middle), len(last)},
		Blocks:  []string{hashBlock(first), hashBlock(middle), hashBlock(middle), hashBlock(last)}}
	raw, _ := json.Marshal(m)
	send("POST", uploadPath, "alpha", "application/json", raw, 400)
	cache.EnableContentBlocks()
	for _, lengths := range [][]int{{}, {1, 2, 3, 4}, {uploadBlock + 1, 900000, 900000, 1},
		{len(first), len(middle) + 1, len(middle) - 1, len(last)}, {len(first), len(middle), len(middle), len(last) - 1}} {
		invalid := m
		invalid.Lengths = lengths
		b, _ := json.Marshal(invalid)
		send("POST", uploadPath, "alpha", "application/json", b, 400)
	}
	cache.total = 2 << 30
	send("POST", uploadPath, "alpha", "application/json", raw, 507)
	cache.total = 1 << 30
	send("POST", uploadPath, "alpha", "application/json", raw, 200)
	cache.total = 0
	plan := func(key, expected string) string {
		w := send("POST", uploadPath, key, "application/json", raw, 200)
		var p struct {
			Version int
			Missing []int
			Ticket  string
		}
		if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Version != 2 || fmt.Sprint(p.Missing) != expected {
			t.Fatal(w.Body.String())
		}
		return p.Ticket
	}
	ticket := plan("alpha", "[0 1 3]")
	path := uploadPath + "/" + ticket + "/missing"
	send("PUT", path, "beta", "", first, 404)
	send("PUT", path, "alpha", "", first, 422)
	ticket = plan("alpha", "[1 3]")
	path = uploadPath + "/" + ticket + "/missing"
	send("PUT", path, "alpha", "", bytes.Repeat([]byte("a"), len(middle)), 422)
	send("PUT", path, "alpha", "", bytes.Join([][]byte{middle, last}, nil), 204)
	if calls.Load() != 0 {
		t.Fatal("staging dispatched a request")
	}
	w := send("POST", "/v1/responses", "alpha", uploadType, []byte(ticket), 200)
	if w.Header().Get("X-Lab-Sha256") != m.Hash || w.Header().Get("X-Aihub-Responses-Content-Blocks") != "1" {
		t.Fatal("bad reconstruction or capability")
	}
	send("POST", "/v1/responses", "alpha", uploadType, []byte(ticket), 409)
	plan("alpha", "[]")
	plan("beta", "[0 1 3]")
	if calls.Load() != 1 {
		t.Fatal("ticket replayed")
	}
}

// A truncated first upload must keep every complete verified block and never invoke Responses.
func TestResponsesUploadResumesPartialWhole(t *testing.T) {
	s := NewResponsesUpload(64 << 20)
	r, calls := uploadTestRouter(s, 0)
	send := func(method, path string, body []byte) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, bytes.NewReader(body))
		q.Header.Set("Authorization", "Bearer alpha")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}
	data := make([]byte, 5*uploadBlock+33001)
	for i := range data {
		data[i] = byte(i/uploadBlock + 'a')
	}
	m := uploadManifest{FineTail: true, Hash: hashBlock(data), Size: len(data)}
	start := 0
	for i := 0; i < m.count(); i++ {
		end := start + m.span(i)
		m.Blocks = append(m.Blocks, hashBlock(data[start:end]))
		start = end
	}
	manifest, _ := json.Marshal(m)
	plan := func() (string, []int) {
		w := send("POST", uploadPath, manifest)
		var p struct {
			Ticket  string
			Missing []int
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Code)
		}
		return p.Ticket, p.Missing
	}
	ticket, _ := plan()
	if got := send("PUT", uploadPath+"/"+ticket+"/all", data[:2*uploadBlock+123]).Code; got != 422 {
		t.Fatal(got)
	}
	_, missing := plan()
	if len(missing) == 0 || missing[0] != 2 || calls.Load() != 0 {
		t.Fatal(missing, calls.Load())
	}
}

func TestResponsesUploadTimeoutAt100Offsets(t *testing.T) {
	body := make([]byte, 8*uploadBlock+32781)
	for i := range body {
		body[i] = 'a' + byte(i/uploadBlock)
	}
	copy(body, []byte(`{"input":"`))
	copy(body[len(body)-2:], []byte(`"}`))
	m := uploadManifest{FineTail: true, Size: len(body), Hash: hashBlock(body)}
	var offsets []int
	for start := 0; start < len(body); {
		i := len(offsets)
		offsets = append(offsets, start)
		end := start + m.span(i)
		m.Blocks = append(m.Blocks, hashBlock(body[start:end]))
		start = end
	}
	jsonManifest, _ := json.Marshal(m)
	for trial := 0; trial < 100; trial++ {
		cache := NewResponsesUpload(256 << 20)
		router, calls := uploadTestRouter(cache, 0)
		send := func(method, path, typ string, b []byte, cut int) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer alpha")
			req.Header.Set("Content-Type", typ)
			if cut >= 0 {
				req.Body = &labReadTimeout{req.Body, cut}
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			return w
		}
		plan := func() (string, []int) {
			w := send("POST", uploadPath, "application/json", jsonManifest, -1)
			var p struct {
				Ticket  string
				Missing []int
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
				t.Fatal(trial, w.Code)
			}
			return p.Ticket, p.Missing
		}
		token, _ := plan()
		cut := trial * (len(body) - 1) / 99
		if code := send("PUT", uploadPath+"/"+token+"/all", "application/octet-stream", body, cut).Code; code != 408 {
			t.Fatal(trial, code)
		}
		token, missing := plan()
		for _, i := range missing {
			if offsets[i]+m.span(i) <= cut {
				t.Fatal("resent verified block", trial, i)
			}
			if w := send("PUT", uploadPath+"/"+token+"/"+strconv.Itoa(i), "application/octet-stream", body[offsets[i]:offsets[i]+m.span(i)], -1); w.Code != 204 {
				t.Fatal(trial, w.Code)
			}
		}
		if calls.Load() != 0 {
			t.Fatal("premature model call")
		}
		w := send("POST", "/v1/responses", uploadType, []byte(token), -1)
		if w.Code != 200 || w.Header().Get("X-Lab-Sha256") != m.Hash || calls.Load() != 1 {
			t.Fatal(trial, w.Code)
		}
		cache.mu.Lock()
		cache.timer.Stop()
		cache.mu.Unlock()
	}
}
