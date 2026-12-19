package rcon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
)

// fakeServer speaks enough RCON to test the client.
func fakeServer(t *testing.T, password string, handle func(string) string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					var n int32
					if binary.Read(c, binary.LittleEndian, &n) != nil {
						return
					}
					buf := make([]byte, n)
					if _, err := io.ReadFull(c, buf); err != nil {
						return
					}
					id := int32(binary.LittleEndian.Uint32(buf))
					typ := int32(binary.LittleEndian.Uint32(buf[4:]))
					body := string(bytes.TrimRight(buf[8:], "\x00"))
					send := func(id, typ int32, s string) {
						var b bytes.Buffer
						binary.Write(&b, binary.LittleEndian, int32(len(s)+10))
						binary.Write(&b, binary.LittleEndian, id)
						binary.Write(&b, binary.LittleEndian, typ)
						b.WriteString(s)
						b.Write([]byte{0, 0})
						c.Write(b.Bytes())
					}
					switch typ {
					case typeAuth:
						if body != password {
							id = -1
						}
						send(id, typeCommand, "")
					case typeCommand:
						send(id, typeResponse, handle(body))
					}
				}
			}(c)
		}
	}()
	return l.Addr().String()
}

func TestExec(t *testing.T) {
	addr := fakeServer(t, "pw", func(cmd string) string {
		if cmd == "list" {
			return "There are 1 of a max of 20 players online: Steve"
		}
		return "Unknown command"
	})
	c, err := Dial(context.Background(), addr, "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	out, err := c.Exec(context.Background(), "list")
	if err != nil || out != "There are 1 of a max of 20 players online: Steve" {
		t.Fatalf("%q %v", out, err)
	}
	out, _ = c.Exec(context.Background(), "nope")
	if out != "Unknown command" {
		t.Fatal(out)
	}
}

func TestBadPassword(t *testing.T) {
	addr := fakeServer(t, "pw", func(string) string { return "" })
	if _, err := Dial(context.Background(), addr, "wrong"); !errors.Is(err, ErrAuth) {
		t.Fatalf("got %v", err)
	}
}

func TestCommandTooLong(t *testing.T) {
	addr := fakeServer(t, "pw", func(string) string { return "" })
	c, _ := Dial(context.Background(), addr, "pw")
	defer c.Close()
	if _, err := c.Exec(context.Background(), string(make([]byte, 2000))); err == nil {
		t.Fatal("want error")
	}
}
