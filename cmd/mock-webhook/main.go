// Command mock-webhook is a local development receiver for OpsFlow report
// notifications. It prints incoming JSON envelopes and optionally verifies the
// X-OpsFlow-Signature HMAC header.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const maxBodyBytes = 4 << 20

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address")
	path := flag.String("path", "/hook", "webhook path")
	secret := flag.String("secret", os.Getenv("MOCK_WEBHOOK_SECRET"), "optional shared secret to verify X-OpsFlow-Signature")
	quiet := flag.Bool("quiet", false, "print only summary lines instead of the full pretty JSON")
	flag.Parse()

	route := strings.TrimSpace(*path)
	if route == "" {
		route = "/hook"
	}
	if !strings.HasPrefix(route, "/") {
		route = "/" + route
	}

	handler := newHandler(route, *secret, os.Stdout, time.Now, *quiet)
	log.Printf("mock webhook listening on http://%s%s (signature verification: %t)", *addr, route, *secret != "")
	server := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func newHandler(path, secret string, out io.Writer, now func() time.Time, quiet bool) http.Handler {
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		if len(body) > maxBodyBytes {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}

		signature := r.Header.Get("X-OpsFlow-Signature")
		signatureStatus := "ignored (no secret configured)"
		if secret != "" {
			expected := "sha256=" + hex.EncodeToString(hmacSHA256([]byte(secret), body))
			if !hmac.Equal([]byte(expected), []byte(signature)) {
				mu.Lock()
				fmt.Fprintf(out, "\n[%s] %s %s signature=INVALID (got %q, want %q)\n",
					now().Format(time.RFC3339), r.Method, r.URL.Path, signature, expected)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprintln(w, `{"error":"invalid signature"}`)
				return
			}
			signatureStatus = "valid"
		}

		mu.Lock()
		writeEnvelope(out, now(), r, signatureStatus, body, quiet)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, `{"received":true}`)
	})
	return mux
}

func writeEnvelope(out io.Writer, ts time.Time, r *http.Request, signatureStatus string, body []byte, quiet bool) {
	fmt.Fprintf(out, "\n[%s] %s %s signature=%s body=%d bytes\n",
		ts.Format(time.RFC3339), r.Method, r.URL.Path, signatureStatus, len(body))

	var head struct {
		Event   string `json:"event"`
		Title   string `json:"title"`
		Result  string `json:"result"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(body, &head); err == nil && head.Event != "" {
		fmt.Fprintf(out, "  event=%s result=%s title=%s\n", head.Event, head.Result, head.Title)
		if head.Summary != "" {
			fmt.Fprintf(out, "  summary=%s\n", head.Summary)
		}
	}
	if quiet {
		return
	}

	var pretty bytes.Buffer
	if err := json.Indent(&pretty, bytes.TrimSpace(body), "", "  "); err == nil {
		fmt.Fprintln(out, pretty.String())
		return
	}
	fmt.Fprintf(out, "%s\n", body)
}

func hmacSHA256(key, body []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(body)
	return mac.Sum(nil)
}
