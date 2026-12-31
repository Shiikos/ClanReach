package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
)

// 通话助手要「只听对方」：tracker 转发 HiDeck → 浏览器这一路 WebSocket 时，
// 在读 HiDeck 连接的地方顺手把每个二进制帧（对方的 μ-law 声音）复制一份给助手。
// 浏览器 → HiDeck（你的麦克风）那一路完全不碰。

type audioTapKey struct{}

type audioTap struct{ them, me func([]byte) }

// WithAudioTap 让这次转发把声音帧复制出来：them 收 HiDeck 发回来的（对方），me 收浏览器发过去的（我）。
// 两个函数都必须马上返回。
func WithAudioTap(ctx context.Context, them, me func([]byte)) context.Context {
	return context.WithValue(ctx, audioTapKey{}, audioTap{them, me})
}

func audioTapFrom(ctx context.Context) (audioTap, bool) {
	t, ok := ctx.Value(audioTapKey{}).(audioTap)
	return t, ok
}

// tapConn 包住到 HiDeck 的连接：读到的（对方）和写出去的（我）都喂给 WebSocket 帧解析。
type tapConn struct {
	net.Conn
	in  *wsFrameTap
	out *wsFrameTap
}

func (c *tapConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && c.in != nil {
		c.in.feed(b[:n])
	}
	return n, err
}

func (c *tapConn) Write(b []byte) (int, error) {
	if c.out != nil {
		c.out.feed(b)
	}
	return c.Conn.Write(b)
}

// wsFrameTap 解析一个方向的字节流：先跳过 HTTP 头（101 响应或升级请求），再一帧一帧取出二进制帧
// （浏览器发的帧带掩码，这里会解开）。
type wsFrameTap struct {
	fn     func([]byte)
	buf    []byte
	header bool // 已经跳过 HTTP 响应头
	off    bool // 解析出错或帧太大：不再解析，转发照常
	binMsg bool // 当前消息是二进制（续帧沿用）
}

const wsTapMaxFrame = 1 << 20

func (t *wsFrameTap) feed(b []byte) {
	if t.off {
		return
	}
	t.buf = append(t.buf, b...)
	if !t.header {
		i := bytes.Index(t.buf, []byte("\r\n\r\n"))
		if i < 0 {
			if len(t.buf) > 16<<10 {
				t.off = true
				t.buf = nil
			}
			return
		}
		t.buf = t.buf[i+4:]
		t.header = true
	}
	for {
		if len(t.buf) < 2 {
			break
		}
		op := t.buf[0] & 0x0f
		masked := t.buf[1]&0x80 != 0
		n := uint64(t.buf[1] & 0x7f)
		h := 2
		switch n {
		case 126:
			if len(t.buf) < 4 {
				return
			}
			n = uint64(binary.BigEndian.Uint16(t.buf[2:4]))
			h = 4
		case 127:
			if len(t.buf) < 10 {
				return
			}
			n = binary.BigEndian.Uint64(t.buf[2:10])
			h = 10
		}
		if n > wsTapMaxFrame {
			t.off = true
			t.buf = nil
			return
		}
		var mask []byte
		if masked {
			if len(t.buf) < h+4 {
				return
			}
			mask = t.buf[h : h+4]
			h += 4
		}
		if uint64(len(t.buf)-h) < n {
			return
		}
		payload := t.buf[h : h+int(n)]
		switch op {
		case 2:
			t.binMsg = true
		case 0:
		default:
			if op < 8 {
				t.binMsg = false
			}
		}
		if (op == 2 || (op == 0 && t.binMsg)) && n > 0 {
			out := make([]byte, n)
			copy(out, payload)
			if mask != nil {
				for i := range out {
					out[i] ^= mask[i%4]
				}
			}
			t.fn(out)
		}
		t.buf = t.buf[h+int(n):]
	}
	if len(t.buf) == 0 {
		t.buf = t.buf[:0]
	} else if cap(t.buf) > 64<<10 {
		t.buf = append([]byte(nil), t.buf...)
	}
}
