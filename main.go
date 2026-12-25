// Эмулятор Yandex Cloud отвечает настоящему провайдеру Yandex для Terraform на локальном адресе.
package main

import (
	"log"
	"net"
	"os"
	"path/filepath"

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
	log.Printf("Эмулятор Yandex Cloud слушает %s", address)
	log.Fatal(cloud.NewServer(address, tls).Serve(listener))
}
