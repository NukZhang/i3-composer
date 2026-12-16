// Package main 组装领域、应用、接口与内存仓储。
package main

import (
	"log"
	"net"
	"net/http"
	"os"

	"i3/fee3/app"
	"i3/fee3/infrastructure/memory"
	"i3/fee3/interfaces/httpapi"
)

const unitID = "fee3"
const unitName = "收费缴费"

func main() {
	store := memory.New()
	mux := httpapi.NewRouter(app.NewGateway(store), httpapi.Meta{Unit: unitID, Name: unitName})
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listen=%s", ln.Addr().String())
	log.Fatal(http.Serve(ln, mux))
}
