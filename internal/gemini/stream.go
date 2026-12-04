package gemini

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// IsSSE reports whether the client requested SSE framing via ?alt=sse or Accept header.
func IsSSE(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("alt")), "sse") {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
}

// StreamWriter frames Gemini streaming chunks as either SSE (without [DONE]) or a
// progressive JSON array, committing HTTP 200 headers only when the first chunk is ready.
type StreamWriter struct {
	w         http.ResponseWriter
	flusher   http.Flusher
	sse       bool
	committed bool
	wroteAny  bool
	closed    bool
}

// NewStreamWriter wraps w for either SSE or progressive JSON array streaming.
func NewStreamWriter(w http.ResponseWriter, sse bool) *StreamWriter {
	flusher, _ := w.(http.Flusher)
	return &StreamWriter{
		w:       w,
		flusher: flusher,
		sse:     sse,
	}
}

// HeadersCommitted reports whether HTTP 200 stream headers have already been written.
func (sw *StreamWriter) HeadersCommitted() bool {
	return sw.committed
}

// WriteChunk encodes and flushes one GenerateContentResponse frame.
func (sw *StreamWriter) WriteChunk(resp GenerateContentResponse) error {
	if sw.closed {
		return fmt.Errorf("stream writer already closed")
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}

	if !sw.committed {
		if sw.sse {
			sw.w.Header().Set("Content-Type", "text/event-stream")
		} else {
			sw.w.Header().Set("Content-Type", "application/json")
		}
		sw.w.Header().Set("Cache-Control", "no-cache")
		sw.w.Header().Set("Connection", "keep-alive")
		sw.w.WriteHeader(http.StatusOK)
		sw.committed = true
		if !sw.sse {
			if _, err := sw.w.Write([]byte("[")); err != nil {
				return err
			}
		}
	}

	if sw.sse {
		if _, err := sw.w.Write([]byte("data: ")); err != nil {
			return err
		}
		if _, err := sw.w.Write(payload); err != nil {
			return err
		}
		if _, err := sw.w.Write([]byte("\n\n")); err != nil {
			return err
		}
	} else {
		if sw.wroteAny {
			if _, err := sw.w.Write([]byte(",\n")); err != nil {
				return err
			}
		}
		if _, err := sw.w.Write(payload); err != nil {
			return err
		}
	}

	sw.wroteAny = true
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return nil
}

// Close finalizes a cleanly completed stream (emitting closing ']' in array mode,
// and never emitting [DONE] in SSE mode).
func (sw *StreamWriter) Close() error {
	if sw.closed || !sw.committed {
		return nil
	}
	sw.closed = true
	if !sw.sse {
		if _, err := sw.w.Write([]byte("]\n")); err != nil {
			return err
		}
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return nil
}

// Abort signals an upstream or stream failure. Before headers commit it sends an HTTP error
// JSON response; after headers commit it emits an SSE error chunk or aborts an unclosed JSON array.
func (sw *StreamWriter) Abort(code int, status, message string) {
	if sw.closed {
		return
	}
	if !sw.committed {
		sw.committed = true
		sw.closed = true
		WriteError(sw.w, code, status, message)
		return
	}
	sw.closed = true
	if status == "" {
		status = HTTPStatusToGeminiStatus(code)
	}
	if sw.sse {
		payload, _ := json.Marshal(APIError{
			Error: ErrorBody{Code: code, Message: message, Status: status},
		})
		_, _ = sw.w.Write([]byte("data: "))
		_, _ = sw.w.Write(payload)
		_, _ = sw.w.Write([]byte("\n\n"))
		if sw.flusher != nil {
			sw.flusher.Flush()
		}
		return
	}
	// In alt!=sse JSON array mode, never emit closing ']' so the client decoder fails explicitly.
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	panic(http.ErrAbortHandler)
}
