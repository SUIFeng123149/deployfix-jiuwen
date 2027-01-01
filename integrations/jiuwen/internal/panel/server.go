package panel

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"time"
)

// EventsPath 是协同事件的路由（独立 mux，与 internal/httpapi 的 59 条无关）。
const EventsPath = "/api/v1/jiuwen/events"

// StatusPath 只返回事件来源是否就绪，不返回面板自己编造的事件。
const StatusPath = "/api/v1/jiuwen/status"

// NewHandler 提供真实页面、静态资源、来源状态和只读 SSE 流。
func NewHandler(events []Event, status *SourceStatus, assets fs.FS, watcher *AppendWatcher) http.Handler {
	if status == nil {
		status = &SourceStatus{
			State:   "not_configured",
			Message: "未配置真实事件来源；面板不会生成占位事件",
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc(EventsPath, streamEvents(events, watcher))
	mux.HandleFunc(StatusPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "面板是只读的：只接受 GET", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(*status)
	})
	if assets != nil {
		servePanel(mux, assets)
	}
	return rejectQuery(mux)
}

// Query parameters are not configuration. The source is fixed when the
// process starts and is recorded in /status.
func rejectQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "面板不接受查询参数；事件来源由启动参数固定", http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func streamEvents(events []Event, watcher *AppendWatcher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "面板是只读的：只接受 GET", http.StatusMethodNotAllowed)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "当前连接不支持流式推送", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "retry: 1000\n\n")
		flusher.Flush()

		for _, event := range events {
			if r.Context().Err() != nil {
				return
			}
			payload, err := json.Marshal(eventFrame(event))
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
		if watcher == nil {
			<-r.Context().Done()
			return
		}
		subscription := watcher.Subscribe()
		defer subscription.Close()
		appendStream := subscription.Events()
		for {
			select {
			case <-r.Context().Done():
				return
			case event := <-appendStream:
				payload, err := json.Marshal(eventFrame(event))
				if err != nil {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", payload)
				flusher.Flush()
			}
		}
	}
}

func Handler(events []Event) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(EventsPath, finiteEvents(events))
	return mux
}

func finiteEvents(events []Event) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "面板是只读的：只接受 GET", http.StatusMethodNotAllowed)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "当前连接不支持流式推送", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "retry: 1000\n\n")
		flusher.Flush()
		for _, event := range events {
			payload, err := json.Marshal(eventFrame(event))
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

type frame struct {
	Seq       int    `json:"seq"`
	TS        int64  `json:"ts"`
	Agent     string `json:"agent"`
	Action    string `json:"action"`
	HandoffTo string `json:"handoff_to"`
	Reason    string `json:"reason"`
	Scenario  string `json:"scenario,omitempty"`
}

func eventFrame(event Event) frame {
	stamp := event.TS
	if stamp <= 0 {
		stamp = time.Now().UnixMilli()
	}
	return frame{
		Seq:       event.Seq,
		TS:        stamp,
		Agent:     event.Agent,
		Action:    event.Action,
		HandoffTo: event.HandoffTo,
		Reason:    event.Reason,
		Scenario:  event.Scenario,
	}
}
