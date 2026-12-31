package services

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// #15：服务器接受连接但一直不回应时，发送要在超时后返回错误，而不是永远挂着。
func TestSMTPSendTimesOutWhenServerHangs(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // 不发问候语，模拟卡住的服务器
		}
	}()

	old := smtpSessionTimeout
	smtpSessionTimeout = 300 * time.Millisecond
	defer func() { smtpSessionTimeout = old }()

	m := &Mailer{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@example.com", Security: SecurityNone}
	done := make(chan error, 1)
	go func() {
		_, err := m.SendHTMLWithResult("b@example.com", "s", "<p>x</p>")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("卡住的服务器应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("发送没有超时，一直挂着")
	}
}

func TestRedirectAllMailTo(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var mu sync.Mutex
	var rcpt []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				fmt.Fprint(c, "220 x\r\n")
				data := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					if data {
						if line == "." {
							data = false
							fmt.Fprint(c, "250 ok\r\n")
						}
						continue
					}
					u := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(u, "RCPT TO:"):
						mu.Lock()
						rcpt = append(rcpt, strings.Trim(line[8:], " <>"))
						mu.Unlock()
						fmt.Fprint(c, "250 ok\r\n")
					case u == "DATA":
						data = true
						fmt.Fprint(c, "354 go\r\n")
					case u == "QUIT":
						fmt.Fprint(c, "221 bye\r\n")
						return
					default:
						fmt.Fprint(c, "250 ok\r\n")
					}
				}
			}(c)
		}
	}()

	SetRedirectAllMailTo("et@example.com")
	defer SetRedirectAllMailTo("")

	m := &Mailer{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@example.com", Security: SecurityNone}
	if _, err := m.SendHTMLWithResult("customer@real.com", "s", "<p>x</p>"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(rcpt) != 1 || rcpt[0] != "et@example.com" {
		t.Fatalf("测试模式下应只投递到 et@example.com，实际 %v", rcpt)
	}
}
