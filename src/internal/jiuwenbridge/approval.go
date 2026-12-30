package jiuwenbridge

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxApprovalBody = 32 * 1024

// sessionAuthorizer exposes exactly one managed callback over a loopback-only
// HTTP endpoint. The bearer key is random per run and never added to events.
// It is not a general command API: only requests already analyzed as T2/T3 by
// deployfix-mcp reach the callback.
type sessionAuthorizer struct {
	server *http.Server
	token  string
	url    string
	once   sync.Once
}

func newSessionAuthorizer(callback AuthorizeSession) (*sessionAuthorizer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本机会话审批通道失败: %w", err)
	}
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = listener.Close()
		return nil, errors.New("生成会话审批密钥失败")
	}
	a := &sessionAuthorizer{
		token: hex.EncodeToString(keyBytes),
		url:   "http://" + listener.Addr().String() + "/approval",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /approval", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !a.authorized(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"approved":false,"error":"unauthorized"}`)
			return
		}
		limited := http.MaxBytesReader(w, r.Body, maxApprovalBody)
		var request RequestApproval
		decoder := json.NewDecoder(limited)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"approved":false,"error":"invalid_request"}`)
			return
		}
		if request.ID == "" || request.Kind == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"approved":false,"error":"missing_request_identity"}`)
			return
		}
		approved := false
		if callback != nil {
			approved = callback(request)
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"approved": approved})
	})
	a.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       15 * time.Second,
	}
	go func() { _ = a.server.Serve(listener) }()
	return a, nil
}

// StartSessionAuthorizer is exported only for an end-to-end package test.
// Production obtains the same object through Bridge.Start's AuthorizeSession.
func StartSessionAuthorizer(callback AuthorizeSession) (
	*SessionAuthorization, error,
) {
	a, err := newSessionAuthorizer(callback)
	if err != nil {
		return nil, err
	}
	return &SessionAuthorization{inner: a}, nil
}

type SessionAuthorization struct{ inner *sessionAuthorizer }

func (a *SessionAuthorization) URL() string {
	if a == nil || a.inner == nil {
		return ""
	}
	return a.inner.URL()
}

func (a *SessionAuthorization) Token() string {
	if a == nil || a.inner == nil {
		return ""
	}
	return a.inner.Token()
}

func (a *SessionAuthorization) Close() {
	if a != nil && a.inner != nil {
		a.inner.Close()
	}
}

func (a *sessionAuthorizer) authorized(r *http.Request) bool {
	if a == nil || r == nil || r.URL.Path != "/approval" {
		return false
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(prefix):]), []byte(a.token)) == 1
}

func (a *sessionAuthorizer) URL() string {
	if a == nil {
		return ""
	}
	return a.url
}

func (a *sessionAuthorizer) Token() string {
	if a == nil {
		return ""
	}
	return a.token
}

func (a *sessionAuthorizer) Close() {
	if a == nil {
		return
	}
	a.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = a.server.Shutdown(ctx)
	})
}
