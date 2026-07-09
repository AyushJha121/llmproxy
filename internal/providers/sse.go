package providers

import (
	"bufio"
	"io"
	"strings"
)

// scanSSE reads a Server-Sent Events stream and invokes fn with the payload of
// each "data:" line. It stops when the stream ends, the sentinel "[DONE]" is
// seen, or fn returns an error.
func scanSSE(r io.Reader, fn func(data string) error) error {
	scanner := bufio.NewScanner(r)
	// LLM responses can carry large single-line JSON payloads; grow the buffer
	// well beyond the default 64KB to avoid bufio.ErrTooLong.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			if data == "[DONE]" {
				return nil
			}
			continue
		}
		if err := fn(data); err != nil {
			return err
		}
	}
	return scanner.Err()
}
