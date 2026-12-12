package main

import (
	"embed"
	"flag"
	"log"
	"net/http"
)

//go:embed static/index.html
var page embed.FS

// wss 为纯客户端静态服务：只托管内置调试页，页面作为 WebSocket 客户端连接 restapi 的 /ws/events，
// 自身不持有引擎、总线或审计。
func main() {
	addr := flag.String("addr", ":8081", "listen address")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		data, err := page.ReadFile("static/index.html")
		if err != nil {
			http.Error(w, "debug page not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})

	log.Fatal(http.ListenAndServe(*addr, mux))
}
