//go:build darwin

package main

import (
	"fmt"
	"syscall"
	"time"
)

// A goroutine reads from a socket, and another closes it.
func main() {
	for _, s := range []struct {
		name               string
		domain, typ, proto int
	}{
		{"PF_ROUTE", syscall.AF_ROUTE, syscall.SOCK_RAW, 0},
		{"UDP", syscall.AF_INET, syscall.SOCK_DGRAM, 0},
	} {
		fd, err := syscall.Socket(s.domain, s.typ, s.proto)
		if err != nil {
			panic(err)
		}
		ended := make(chan error, 1)
		go func() {
			for { // a route socket has messages of its own
				if _, err := syscall.Read(fd, make([]byte, 2048)); err != nil {
					ended <- err
					return
				}
			}
		}()
		time.Sleep(200 * time.Millisecond)
		fmt.Printf("%s: close = %v\n", s.name, syscall.Close(fd))
		select {
		case err := <-ended:
			fmt.Printf("%s: read ended: %v\n", s.name, err)
		case <-time.After(5 * time.Second):
			fmt.Printf("%s: read has not ended after 5 seconds\n", s.name)
		}
	}
}
