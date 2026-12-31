package services

import (
	"bytes"
	"encoding/binary"
	"math"
	"sync"
	"testing"
	"time"
)

func pcmToULaw(v int16) byte {
	s := int(v)
	sign := 0
	if s < 0 {
		sign = 0x80
		s = -s
	}
	if s > 32635 {
		s = 32635
	}
	s += 0x84
	exp := 7
	for m := 0x4000; s&m == 0 && exp > 0; m >>= 1 {
		exp--
	}
	return ^byte(sign | exp<<4 | (s>>(exp+3))&0x0f)
}

func wsFrame(payload []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(0x82)
	if len(payload) < 126 {
		b.WriteByte(byte(len(payload)))
	} else {
		b.WriteByte(126)
		_ = binary.Write(&b, binary.BigEndian, uint16(len(payload)))
	}
	b.Write(payload)
	return b.Bytes()
}

func TestWSFrameTapSplitsFramesAcrossReads(t *testing.T) {
	var got [][]byte
	tap := &wsFrameTap{fn: func(b []byte) { got = append(got, b) }}
	stream := []byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n\r\n")
	a := bytes.Repeat([]byte{1}, 160)
	b := bytes.Repeat([]byte{2}, 300)
	stream = append(stream, wsFrame(a)...)
	stream = append(stream, 0x81, 2, 'h', 'i') // 文字帧不要
	stream = append(stream, wsFrame(b)...)
	for i := 0; i < len(stream); i += 7 {
		j := i + 7
		if j > len(stream) {
			j = len(stream)
		}
		tap.feed(stream[i:j])
	}
	if len(got) != 2 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) {
		t.Fatalf("got %d frames", len(got))
	}
}

// 浏览器发给 HiDeck 的那一路：先是升级请求，帧都带掩码。
func TestWSFrameTapUnmasksClientFrames(t *testing.T) {
	var got [][]byte
	tap := &wsFrameTap{fn: func(b []byte) { got = append(got, b) }}
	stream := []byte("GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\n\r\n")
	payload := bytes.Repeat([]byte{0x55, 0x10, 0xff}, 60)[:160]
	key := []byte{9, 8, 7, 6}
	stream = append(stream, 0x82, 0x80|126, 0, byte(len(payload)))
	stream = append(stream, key...)
	for i, c := range payload {
		stream = append(stream, c^key[i%4])
	}
	for i := 0; i < len(stream); i += 5 {
		j := i + 5
		if j > len(stream) {
			j = len(stream)
		}
		tap.feed(stream[i:j])
	}
	if len(got) != 1 || !bytes.Equal(got[0], payload) {
		t.Fatalf("got %d frames", len(got))
	}
}

func TestULawRoundTrip(t *testing.T) {
	for _, v := range []int16{0, 100, -100, 1000, -5000, 20000} {
		back := ULawToPCM([]byte{pcmToULaw(v)})[0]
		if math.Abs(float64(back-v)) > math.Abs(float64(v))/10+20 {
			t.Fatalf("%d -> %d", v, back)
		}
	}
}

// 两段说话（各 1 秒）中间停 1 秒：应该认出两句，并且给出建议。
func TestCallAssistSplitsSentences(t *testing.T) {
	var mu sync.Mutex
	var wavs int
	var saved []AssistLine
	deps := AssistDeps{
		Transcribe: func(wav []byte) (string, error) {
			mu.Lock()
			wavs++
			n := wavs
			mu.Unlock()
			if len(wav) < 44+8000 { // 至少半秒
				t.Errorf("segment too short: %d bytes", len(wav))
			}
			return map[int]string{1: "Hi, who is this?", 2: "我们需要目录", 3: "Sure, I will send it."}[n], nil
		},
		Translate: func(text string) (AssistTranslation, error) {
			if detectLang(text) == "zh" {
				return AssistTranslation{Lang: "zh", En: "[en]" + text}, nil
			}
			return AssistTranslation{Lang: "en", Zh: "[zh]" + text}, nil
		},
		Suggest: func(accountID int64, purpose string, lines []AssistLine, avoid []AssistReply) ([]AssistReply, error) {
			return []AssistReply{{Say: "ok", Mean: "好"}}, nil
		},
		Save: func(logID, accountID int64, l AssistLine) {
			mu.Lock()
			saved = append(saved, l)
			mu.Unlock()
		},
	}
	a := NewCallAssist()
	push, pushMe := a.Start("m1", "lease", deps)
	a.Bind("m1", 7, 3, "")
	s := a.Get("m1", "lease")
	if a.Get("m1", "wrong") != nil {
		t.Fatal("lease not checked")
	}
	ch, cancel := s.Subscribe()
	defer cancel()

	frame := func(loud bool, i int) []byte {
		f := make([]byte, 160)
		for k := range f {
			v := int16(30)
			if loud {
				v = int16(8000 * math.Sin(2*math.Pi*300*float64(i*160+k)/8000))
			}
			f[k] = pcmToULaw(v)
		}
		return f
	}
	i := 0
	feed := func(loud bool, n int) {
		for ; n > 0; n-- {
			push(frame(loud, i))
			pushMe(frame(false, i))
			i++
			time.Sleep(time.Millisecond)
		}
	}
	feed(false, 20)
	feed(true, 50)
	feed(false, 50)
	feed(true, 50)
	feed(false, 50)
	for k := 0; k < 100; k++ { // 我说一句
		pushMe(frame(k < 50, i))
		i++
		time.Sleep(time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	a.Finish("m1")

	var lines, suggests int
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-ch:
			switch ev.Type {
			case "line":
				if ev.Line.Trans != "" {
					lines++
				}
			case "suggest":
				suggests++
			case "end":
				done = true
			}
		case <-deadline:
			t.Fatal("timeout")
		}
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if wavs != 3 {
		t.Fatalf("want 3 segments, got %d", wavs)
	}
	var me, zh int
	for _, l := range saved {
		if l.Who == SpeakerMe {
			me++
		}
		if l.Lang == "zh" && l.Trans == "[en]我们需要目录" {
			zh++
		}
	}
	if len(saved) != 3 || me != 1 || zh != 1 {
		t.Fatalf("saved = %+v", saved)
	}
	if lines < 1 {
		t.Fatalf("no translated line events")
	}
}

func TestParseAssistTranslation(t *testing.T) {
	tr := parseAssistTranslation("```json\n{\"lang\":\"es\",\"zh\":\"你好\",\"en\":\"Hello\"}\n```")
	if tr.Lang != "es" || tr.Zh != "你好" || tr.En != "Hello" {
		t.Fatalf("%+v", tr)
	}
}

func TestParseAssistReplies(t *testing.T) {
	r, err := parseAssistReplies("```json\n{\"replies\":[{\"say\":\"A\",\"mean\":\"甲\"},{\"say\":\"B\"},{\"say\":\"C\"}]}\n```")
	if err != nil || len(r) != 2 || r[0].Mean != "甲" {
		t.Fatalf("%v %+v", err, r)
	}
}
