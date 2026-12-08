package ui

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// compressMinBytes is the smallest answer worth compressing; below it the
// gzip header and the CPU cost outweigh the bytes saved.
const compressMinBytes = 1024

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// compressed returns the writer an answer to request goes through, and the
// function that must run after the answer is written. The answer is gzipped
// when the client accepts gzip, the request is not HEAD, and the answer is
// a compressible type of at least compressMinBytes with no encoding of its
// own; otherwise it passes through unchanged.
func compressed(response http.ResponseWriter, request *http.Request) (http.ResponseWriter, func()) {
	if request.Method == http.MethodHead || !acceptsGzip(request.Header) {
		return response, func() {}
	}

	writer := &gzipResponseWriter{ResponseWriter: response}
	return writer, writer.finish
}

// acceptsGzip reports whether an Accept-Encoding header admits gzip, by name
// or as `*`, with a non-zero quality.
func acceptsGzip(header http.Header) bool {
	for _, field := range header.Values("Accept-Encoding") {
		for _, part := range strings.Split(field, ",") {
			coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
			coding = strings.ToLower(strings.TrimSpace(coding))
			if coding != "gzip" && coding != "*" {
				continue
			}
			quality := 1.0
			for _, param := range strings.Split(params, ";") {
				if name, value, ok := strings.Cut(strings.TrimSpace(param), "="); ok && strings.EqualFold(strings.TrimSpace(name), "q") {
					parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
					if err != nil {
						parsed = 0
					}
					quality = parsed
				}
			}
			if quality > 0 {
				return true
			}
		}
	}

	return false
}

// compressibleType reports whether a Content-Type is text that gzip shrinks.
func compressibleType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	return strings.HasPrefix(mediaType, "text/") ||
		mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") ||
		mediaType == "application/javascript" || mediaType == "image/svg+xml"
}

// gzipResponseWriter holds back the start of an answer until it knows
// whether to compress it: a status that carries no body, an answer of
// another type or one already encoded passes through at once; otherwise the
// first compressMinBytes are buffered, and the answer is compressed only
// when it grows past them.
type gzipResponseWriter struct {
	http.ResponseWriter
	status  int
	pending bytes.Buffer
	decided bool
	gzip    *gzip.Writer
}

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.status != 0 || w.decided {
		return
	}
	w.status = status
	header := w.Header()
	if status < http.StatusOK || status == http.StatusNoContent || status == http.StatusNotModified ||
		header.Get("Content-Encoding") != "" || !compressibleType(header.Get("Content-Type")) {
		w.pass()
	}
}

func (w *gzipResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.decided {
		if w.gzip != nil {
			return w.gzip.Write(data)
		}
		return w.ResponseWriter.Write(data)
	}

	w.pending.Write(data)
	if w.pending.Len() >= compressMinBytes {
		if err := w.startGzip(); err != nil {
			return 0, err
		}
	}

	return len(data), nil
}

// pass writes the held status and bytes as they are and stops holding.
func (w *gzipResponseWriter) pass() {
	w.decided = true
	w.ResponseWriter.WriteHeader(w.status)
}

// startGzip sends the headers of a compressed answer and the bytes held so far.
func (w *gzipResponseWriter) startGzip() error {
	w.decided = true
	header := w.Header()
	header.Set("Content-Encoding", "gzip")
	header.Add("Vary", "Accept-Encoding")
	header.Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.status)

	w.gzip = gzipWriters.Get().(*gzip.Writer)
	w.gzip.Reset(w.ResponseWriter)
	_, err := w.gzip.Write(w.pending.Bytes())
	w.pending.Reset()
	return err
}

// finish completes the answer: it closes the compressed stream, or writes a
// short answer that was held back as it is.
func (w *gzipResponseWriter) finish() {
	if w.gzip != nil {
		_ = w.gzip.Close()
		gzipWriters.Put(w.gzip)
		w.gzip = nil
		return
	}
	if w.status == 0 {
		return
	}
	if !w.decided {
		w.pass()
	}
	if w.pending.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.pending.Bytes())
		w.pending.Reset()
	}
}

// Unwrap lets http.ResponseController reach the server's writer.
func (w *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
