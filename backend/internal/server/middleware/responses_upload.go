package middleware

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	bodyutil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

const uploadBlock = 1 << 20
const uploadTTL = 10 * time.Minute
const uploadType = "application/vnd.aihub.upload-ticket"
const uploadPath = "/v1/sub2api/upload"
const uploadBatchLimit = 8 << 20

const (
	uploadCacheBytes       int64 = 2 << 30
	uploadCacheBytesPerKey       = 512 << 20
	uploadCacheBlocks            = 4096
)

type blockKey struct {
	owner int64
	id    string
}
type storedBlock struct {
	data  []byte
	until time.Time
}
type uploadManifest struct {
	FineTail bool     `json:"fine_tail,omitempty"`
	Size     int      `json:"size"`
	Hash     string   `json:"hash"`
	Blocks   []string `json:"blocks"`
	Lengths  []int    `json:"lengths,omitempty"`
}

// V2 lets the client choose content boundaries. Never allocate from an
// unvalidated length, even for a block that appears to be cached.
func (m uploadManifest) validLayout(v2 bool) bool {
	if m.Lengths == nil {
		return len(m.Blocks) == m.count()
	}
	if !v2 || m.FineTail || m.Size > 64<<20 || len(m.Lengths) != len(m.Blocks) || len(m.Lengths) > 300 {
		return false
	}
	total := 0
	for i, n := range m.Lengths {
		if n <= 0 || n > uploadBlock || (n < 16<<10 && i != len(m.Lengths)-1) {
			return false
		}
		total += n
	}
	return total == m.Size
}

func (m uploadManifest) tailStep() int {
	if m.FineTail {
		return 16 << 10
	}
	return uploadBlock
}
func (m uploadManifest) count() int {
	tail := m.Size % uploadBlock
	return m.Size/uploadBlock + (tail+m.tailStep()-1)/m.tailStep()
}
func (m uploadManifest) span(i int) int {
	if m.Lengths != nil {
		return m.Lengths[i]
	}
	full := m.Size / uploadBlock
	if i < full {
		return uploadBlock
	}
	return min(m.tailStep(), m.Size%uploadBlock-(i-full)*m.tailStep())
}

type uploadTicket struct {
	manifest uploadManifest
	missing  []int
	until    time.Time
}

// Volatile and scoped to an authenticated key. Only a consumed ticket reaches the model handler.
type ResponsesUpload struct {
	mu            sync.Mutex
	contentBlocks bool
	maxBody       int64
	blocks        map[blockKey]storedBlock
	tickets       map[blockKey]uploadTicket
	perKey        map[int64]int
	total         int64
	timer         *time.Timer
	receivers     chan struct{}
}

func NewResponsesUpload(maxBody int64) *ResponsesUpload {
	return &ResponsesUpload{maxBody: min(int64(256<<20), maxBody), blocks: make(map[blockKey]storedBlock), tickets: make(map[blockKey]uploadTicket), perKey: make(map[int64]int), receivers: make(chan struct{}, 8)}
}

func (s *ResponsesUpload) EnableContentBlocks() {
	s.contentBlocks = true
}

// One timer per active cache. Idle gateways release the data too.
func (s *ResponsesUpload) scheduleLocked() {
	if s.timer == nil {
		s.timer = time.AfterFunc(time.Minute, s.expire)
	}
}
func (s *ResponsesUpload) expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, b := range s.blocks {
		if !now.Before(b.until) {
			delete(s.blocks, k)
			s.total -= int64(len(b.data))
			s.perKey[k.owner] -= len(b.data)
			if s.perKey[k.owner] == 0 {
				delete(s.perKey, k.owner)
			}
		}
	}
	for k, t := range s.tickets {
		if !now.Before(t.until) {
			delete(s.tickets, k)
		}
	}
	s.timer = nil
	if len(s.blocks)+len(s.tickets) > 0 {
		s.scheduleLocked()
	}
}
func validBlockHash(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, b := range []byte(v) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}
func hashBlock(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }

func (s *ResponsesUpload) Plan(c *gin.Context) {
	key, ok := GetAPIKeyFromContext(c)
	if !ok {
		c.AbortWithStatus(401)
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 24<<10))
	var m uploadManifest
	if err != nil || json.Unmarshal(b, &m) != nil || m.Size < 2<<20 || int64(m.Size) > s.maxBody || !validBlockHash(m.Hash) || !m.validLayout(s.contentBlocks) {
		c.AbortWithStatus(400)
		return
	}
	sizes := make(map[string]int, len(m.Blocks))
	for i, id := range m.Blocks {
		if !validBlockHash(id) || (sizes[id] != 0 && sizes[id] != m.span(i)) {
			c.AbortWithStatus(400)
			return
		}
		sizes[id] = m.span(i)
	}
	var random [24]byte
	rand.Read(random[:])
	token := hex.EncodeToString(random[:])
	now := time.Now()
	until := now.Add(uploadTTL)
	s.mu.Lock()
	ownerTickets := 0
	for k := range s.tickets {
		if k.owner == key.ID {
			ownerTickets++
		}
	}
	if len(s.tickets) >= 1024 || ownerTickets >= 16 {
		s.mu.Unlock()
		c.AbortWithStatus(429)
		return
	}
	missing := make([]int, 0, len(m.Blocks))
	seen := make(map[string]bool)
	newBytes, newBlocks := 0, 0
	for i, id := range m.Blocks {
		k := blockKey{key.ID, id}
		if stored, ok := s.blocks[k]; ok && now.Before(stored.until) {
			stored.until = until
			s.blocks[k] = stored
		} else if !seen[id] {
			missing = append(missing, i)
			if !ok {
				newBytes += m.span(i)
				newBlocks++
			}
		}
		seen[id] = true
	}
	// Avoid asking for a large PUT when the cache is already full. store
	// checks again under the lock because other uploads can finish first.
	if !s.fitsLocked(key.ID, newBytes, newBlocks) {
		s.mu.Unlock()
		c.AbortWithStatus(http.StatusInsufficientStorage)
		return
	}
	s.tickets[blockKey{key.ID, token}] = uploadTicket{manifest: m, missing: missing, until: until}
	s.scheduleLocked()
	s.mu.Unlock()
	c.Header("Cache-Control", "no-store")
	version := 1
	if m.Lengths != nil {
		version = 2
	}
	c.JSON(200, gin.H{"version": version, "whole": true, "ticket": token, "missing": missing})
}

func (s *ResponsesUpload) Put(c *gin.Context) {
	key, ok := GetAPIKeyFromContext(c)
	if !ok {
		c.AbortWithStatus(401)
		return
	}
	tk := blockKey{key.ID, c.Param("ticket")}
	s.mu.Lock()
	ticket, ok := s.tickets[tk]
	s.mu.Unlock()
	if !ok || !time.Now().Before(ticket.until) {
		c.AbortWithStatus(404)
		return
	}
	first, last := 0, len(ticket.manifest.Blocks)
	wireLimit := int64(ticket.manifest.Size)
	switch c.Param("index") {
	case "all":
		if ticket.manifest.Size > 64<<20 {
			c.AbortWithStatus(413)
			return
		}
	case "missing":
		if ticket.manifest.Lengths == nil || len(ticket.missing) == 0 {
			c.AbortWithStatus(400)
			return
		}
		wireLimit = 0
		for _, i := range ticket.missing {
			wireLimit += int64(ticket.manifest.span(i))
		}
		if wireLimit > uploadBatchLimit {
			c.AbortWithStatus(413)
			return
		}
		last = len(ticket.missing)
	default:
		index, err := strconv.Atoi(c.Param("index"))
		if err != nil || index < 0 || index >= last {
			c.AbortWithStatus(404)
			return
		}
		first, last = index, index+1
		wireLimit = uploadBlock
	}
	select {
	case s.receivers <- struct{}{}:
		defer func() { <-s.receivers }()
	default:
		c.AbortWithStatus(429)
		return
	}
	var reader io.Reader = http.MaxBytesReader(c.Writer, c.Request.Body, wireLimit)
	switch c.GetHeader("Content-Encoding") {
	case "", "identity":
	case "zstd":
		decoder, err := zstd.NewReader(reader, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(8<<20))
		if err != nil {
			c.AbortWithStatus(400)
			return
		}
		defer decoder.Close()
		reader = decoder
	default:
		c.AbortWithStatus(415)
		return
	}
	for pos := first; pos < last; pos++ {
		i := pos
		if c.Param("index") == "missing" {
			i = ticket.missing[pos]
		}
		expected := ticket.manifest.span(i)
		data := make([]byte, expected)
		if _, err := io.ReadFull(reader, data); err != nil {
			if bodyutil.IsRequestBodyReadTimeout(err) {
				c.AbortWithStatus(408)
			} else if err == io.ErrUnexpectedEOF || err == io.EOF {
				c.AbortWithStatus(422)
			} else {
				c.AbortWithStatus(400)
			}
			return
		}
		id := ticket.manifest.Blocks[i]
		if hashBlock(data) != id {
			c.AbortWithStatus(422)
			return
		}
		if !s.store(blockKey{key.ID, id}, data) {
			c.AbortWithStatus(507)
			return
		}
	}
	var extra [1]byte
	if n, err := io.ReadFull(reader, extra[:]); n != 0 || err != io.EOF {
		c.AbortWithStatus(422)
		return
	}
	c.Status(204)
}

func (s *ResponsesUpload) fitsLocked(owner int64, size, count int) bool {
	return s.total+int64(size) <= uploadCacheBytes &&
		s.perKey[owner]+size <= uploadCacheBytesPerKey &&
		len(s.blocks)+count <= uploadCacheBlocks
}

// Verified blocks remain available if a later socket read fails.
func (s *ResponsesUpload) store(k blockKey, data []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.blocks[k]; ok {
		old.until = time.Now().Add(uploadTTL)
		s.blocks[k] = old
		return true
	}
	if !s.fitsLocked(k.owner, len(data), 1) {
		return false
	}
	s.blocks[k] = storedBlock{data, time.Now().Add(uploadTTL)}
	s.total += int64(len(data))
	s.perKey[k.owner] += len(data)
	s.scheduleLocked()
	return true
}

func (s *ResponsesUpload) Expand(c *gin.Context) {
	if c.FullPath() == "/v1/responses" || c.FullPath() == "/v1/models" {
		c.Header("X-Aihub-Responses-Upload", "1")
		if s.contentBlocks {
			c.Header("X-Aihub-Responses-Content-Blocks", "1")
		}
	}

	if c.Request.Method != "POST" || c.FullPath() != "/v1/responses" || c.GetHeader("Content-Type") != uploadType {
		return
	}
	key, ok := GetAPIKeyFromContext(c)
	if !ok {
		c.AbortWithStatus(401)
		return
	}
	token, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 48))
	if err != nil || len(token) != 48 || c.GetHeader("Content-Encoding") != "" {
		c.AbortWithStatus(400)
		return
	}
	s.mu.Lock()
	tk := blockKey{key.ID, string(token)}
	ticket, ok := s.tickets[tk]
	if !ok || !time.Now().Before(ticket.until) {
		s.mu.Unlock()
		c.AbortWithStatus(409)
		return
	}
	delete(s.tickets, tk)
	m := ticket.manifest
	parts := make([][]byte, len(m.Blocks))
	for i, id := range m.Blocks {
		part, ok := s.blocks[blockKey{key.ID, id}]
		if !ok || len(part.data) != m.span(i) {
			s.mu.Unlock()
			c.AbortWithStatus(412)
			return
		}
		parts[i] = part.data
	}
	s.mu.Unlock()
	if err := bodyutil.ReserveRequestBodyMemory(c.Request.Context(), int64(m.Size)); err != nil {
		c.AbortWithStatus(503)
		return
	}
	body := make([]byte, 0, m.Size)
	for _, part := range parts {
		body = append(body, part...)
	}
	if hashBlock(body) != m.Hash {
		c.AbortWithStatus(422)
		return
	}
	c.Request.Body = bodyutil.NewPrereadBody(body)
	bodyutil.RecordDecodedUpload(c.Request.Context(), len(token), len(body), "blocks")
	c.Request.ContentLength = int64(len(body))
	c.Request.Header.Set("Content-Length", strconv.Itoa(len(body)))
	c.Request.TransferEncoding = nil
	c.Request.Header.Set("Content-Type", "application/json")
}
