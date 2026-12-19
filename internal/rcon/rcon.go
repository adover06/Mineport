// Package rcon is a minimal Minecraft RCON client (Source RCON protocol).
package rcon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	typeResponse = 0
	typeCommand  = 2
	typeAuth     = 3

	maxPayload = 4096 * 4
	maxOutput  = 1 << 20
)

var ErrAuth = errors.New("rcon: authentication failed")

type Client struct {
	mu   sync.Mutex
	conn net.Conn
	id   int32
}

// Dial connects and authenticates.
func Dial(ctx context.Context, addr, password string) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	} else {
		conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	if err := c.write(1, typeAuth, password); err != nil {
		conn.Close()
		return nil, err
	}
	// Servers may send an empty RESPONSE_VALUE before the AUTH_RESPONSE.
	for {
		id, typ, _, err := c.read()
		if err != nil {
			conn.Close()
			return nil, err
		}
		if id == -1 {
			conn.Close()
			return nil, ErrAuth
		}
		if typ == typeCommand { // AUTH_RESPONSE shares value 2
			break
		}
	}
	c.id = 1
	return c, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// Exec runs one command and returns its output.
func (c *Client) Exec(ctx context.Context, cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if dl, ok := ctx.Deadline(); ok {
		c.conn.SetDeadline(dl)
	} else {
		c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	c.id++
	id := c.id
	if err := c.write(id, typeCommand, cmd); err != nil {
		return "", err
	}
	// Minecraft splits replies longer than 4096 bytes over several packets
	// and doesn't mark the last one. After the first packet arrives, send an
	// empty command: commands are answered in order, so every packet before
	// that answer belongs to the real command. (Sending it only after the
	// first reply matters: Minecraft's RCON reader drops the connection if
	// two packets arrive in one TCP read. Unknown packet types also close
	// the connection on recent servers, hence an empty command.)
	rid, _, body, err := c.read()
	if err != nil {
		return "", err
	}
	if rid != id {
		return "", fmt.Errorf("rcon: response id %d, want %d", rid, id)
	}
	if len(body) < 4000 {
		return body, nil // a short reply is always complete
	}
	c.id++
	sentinel := c.id
	if err := c.write(sentinel, typeCommand, ""); err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString(body)
	for {
		rid, _, body, err := c.read()
		if err != nil {
			return "", err
		}
		switch rid {
		case id:
			if out.Len()+len(body) > maxOutput {
				return "", errors.New("rcon: reply too large")
			}
			out.WriteString(body)
		case sentinel:
			return out.String(), nil
		default:
			return "", fmt.Errorf("rcon: response id %d, want %d", rid, id)
		}
	}
}

func (c *Client) write(id, typ int32, body string) error {
	if len(body) > 1446 {
		return errors.New("rcon: command too long")
	}
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, int32(len(body)+10))
	binary.Write(&b, binary.LittleEndian, id)
	binary.Write(&b, binary.LittleEndian, typ)
	b.WriteString(body)
	b.Write([]byte{0, 0})
	_, err := c.conn.Write(b.Bytes())
	return err
}

func (c *Client) read() (id, typ int32, body string, err error) {
	var n int32
	if err = binary.Read(c.conn, binary.LittleEndian, &n); err != nil {
		return
	}
	if n < 10 || n > maxPayload {
		return 0, 0, "", fmt.Errorf("rcon: bad packet length %d", n)
	}
	buf := make([]byte, n)
	if _, err = io.ReadFull(c.conn, buf); err != nil {
		return
	}
	id = int32(binary.LittleEndian.Uint32(buf[0:4]))
	typ = int32(binary.LittleEndian.Uint32(buf[4:8]))
	body = string(bytes.TrimRight(buf[8:], "\x00"))
	return
}
