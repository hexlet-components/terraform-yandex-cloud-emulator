// Эмулятор Yandex Cloud отвечает настоящему провайдеру Yandex для Terraform на локальном адресе.
package main

import (
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/hexlet-components/terraform-yandex-cloud-emulator/internal/cloud"
	"google.golang.org/grpc/credentials"
)

const address = "127.0.0.1:5443"

func main() {
	directory := os.Getenv("CLOUD_TLS_DIR")
	if directory == "" {
		directory = "/opt/cloud/tls"
	}
	tls, err := credentials.NewServerTLSFromFile(filepath.Join(directory, "cert.pem"), filepath.Join(directory, "key.pem"))
	if err != nil {
		log.Fatalf("прочитать сертификат: %v", err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("занять адрес: %v", err)
	}
	port := os.Getenv("WEB_PORT")
	if port == "" {
		port = "8080"
	}
	server, console := cloud.NewServer(address, tls)
	go func() {
		page := &http.Server{Addr: ":" + port, Handler: console, ReadHeaderTimeout: 5 * time.Second}
		log.Fatalf("открыть страницу: %v", page.ListenAndServe())
	}()
	log.Printf("Эмулятор Yandex Cloud слушает %s, страница на порту %s", address, port)
	log.Fatal(server.Serve(listener))
}
