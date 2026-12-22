package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"
)

//go:embed web
var pages embed.FS

const address = "127.0.0.1:8787"

func handler() http.Handler {
	files, err := fs.Sub(pages, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	var viewers sync.Map
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		events := make(chan string, 8)
		viewers.Store(events, true)
		defer viewers.Delete(events)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		fmt.Fprint(w, ": connected\n\n")
		for controller.Flush() == nil {
			select {
			case <-r.Context().Done():
				return
			case message := <-events:
				if _, err := fmt.Fprintf(w, "data: %s\n\n", message); err != nil {
					return
				}
			}
		}
	})
	mux.HandleFunc("POST /demo", func(w http.ResponseWriter, r *http.Request) {
		viewers.Range(func(key, _ any) bool {
			select {
			case key.(chan string) <- "Привет, чат! Оверлей работает 👋":
			default: // Slow overlays must not block other viewers.
			}
			return true
		})
		w.WriteHeader(http.StatusNoContent)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != address || (r.Method == "POST" && r.Header.Get("Origin") != "http://"+address) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func main() {
	server := http.Server{Addr: address, Handler: handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("Панель: http://%s/", address)
	log.Fatal(server.ListenAndServe())
}
