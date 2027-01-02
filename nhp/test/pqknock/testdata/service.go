// Private test fixture. Run as the controller account in a fresh private directory.
package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	info, err := os.Stat(".")
	if err != nil || info.Mode().Perm()&0077 != 0 {
		log.Fatal("run inside a private directory")
	}
	l, err := net.Listen("unix", "service.sock")
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/" || r.Host != "resource.local" {
			http.Error(w, "invalid", 400)
			return
		}
		fmt.Println("PRIVATE_SERVICE_HIT")
		_, _ = fmt.Fprintln(w, "authorized test result 52714")
	})
	s := http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	if err = s.Serve(l); err != nil {
		log.Print(err)
	}
}
