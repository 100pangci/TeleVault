package main

import (
	"context"
	"io"
	"net"
	"sync"
	"time"
)

// forwardUI exposes only the fixed TeleVault HTTP listener. It never accepts a
// destination from clients, and does not mount application data or secrets.
func forwardUI(ctx context.Context) error {
	ln, err := net.Listen("tcp", ":8080")
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		client, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			defer client.Close()
			upstream, err := net.DialTimeout("tcp", "televault:8080", 5*time.Second)
			if err != nil {
				return
			}
			defer upstream.Close()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				io.Copy(upstream, client)
				if c, ok := upstream.(*net.TCPConn); ok {
					c.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				io.Copy(client, upstream)
				if c, ok := client.(*net.TCPConn); ok {
					c.CloseWrite()
				}
			}()
			wg.Wait()
		}()
	}
}
