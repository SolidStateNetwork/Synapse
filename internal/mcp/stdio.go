package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ServeStdio runs a synchronous line-delimited JSON-RPC 2.0 loop over in/out.
// Diagnostic messages go strictly to errOut so stdout carries only JSON-RPC frames.
func ServeStdio(ctx context.Context, srv *Server, in io.Reader, out, errOut io.Writer, caller Caller) error {
	if srv == nil || in == nil || out == nil {
		return errors.New("mcp: server, stdin, and stdout are required")
	}
	if errOut == nil {
		errOut = io.Discard
	}

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), MaxRequestBytes)

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Bytes()
		if len(trimASCIIWhitespace(line)) == 0 {
			continue
		}
		dec := srv.CheckRateLimit(caller.KeyID, caller.RateLimitPerMin)
		if !dec.Allowed {
			resp := errorResponse(nil, CodeRateLimited, "rate limit exceeded")
			if err := writeJSONLine(out, resp); err != nil {
				return err
			}
			continue
		}

		resp := srv.HandleBytes(ctx, caller, line)
		if resp == nil || resp.IsNotification {
			continue
		}
		if err := writeJSONLine(out, resp); err != nil {
			return err
		}
	}

	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			_ = writeJSONLine(out, errorResponse(nil, CodeInvalidRequest, "request line exceeds 1 MiB limit"))
			_, _ = fmt.Fprintf(errOut, "[synapse-mcp] rejected oversized stdio frame\n")
		}
		return err
	}
	return nil
}

func writeJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func trimASCIIWhitespace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
}
