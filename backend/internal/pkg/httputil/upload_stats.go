package httputil

import (
	"context"
	"sync"
)

// UploadSample counts HTTP entity bytes, excluding TLS and HTTP headers.
type UploadSample struct {
	Wire    int64
	Decoded int64
	Mode    string
}

type uploadKey struct{}

func WithUploadSample(ctx context.Context, sample *UploadSample) context.Context {
	return context.WithValue(ctx, uploadKey{}, sample)
}

func RecordDecodedUpload(ctx context.Context, wire, decoded int, mode string) {
	if s, _ := ctx.Value(uploadKey{}).(*UploadSample); s != nil && s.Mode == "" {
		*s = UploadSample{Wire: int64(wire), Decoded: int64(decoded), Mode: mode}
	}
}

type UploadTotals struct {
	Wire       int64 `json:"wire_bytes"`
	Decoded    int64 `json:"decoded_bytes"`
	Requests   int64 `json:"requests"`
	Compressed int64 `json:"compressed"`
	Staged     int64 `json:"staged"`
}

var uploads struct {
	sync.Mutex
	totals UploadTotals
}

func (s UploadSample) Add() {
	uploads.Lock()
	defer uploads.Unlock()
	t := &uploads.totals
	t.Wire += s.Wire
	t.Decoded += s.Decoded
	if s.Decoded > 0 {
		t.Requests++
		switch s.Mode {
		case "blocks":
			t.Staged++
		case "compressed":
			t.Compressed++
		}
	}
}

func ResponsesUploadTotals() UploadTotals {
	uploads.Lock()
	defer uploads.Unlock()
	return uploads.totals
}
