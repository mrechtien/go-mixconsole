package midi

import (
	"reflect"
	"testing"
)

func feedAll(p *Parser, chunks ...[]byte) []Message {
	var got []Message
	for _, chunk := range chunks {
		p.Feed(chunk, func(m Message) { got = append(got, m) })
	}
	return got
}

func TestParserRunningStatusAndFragments(t *testing.T) {
	var p Parser
	got := feedAll(&p,
		[]byte{0xB0, 0x63},
		[]byte{0x00, 0x62, 0x51}, // running status
		[]byte{0xF8},             // realtime in between
		[]byte{0xB0, 0x06, 0x00, 0x26, 0x01},
		[]byte{0xC0, 0x05, 0x06}, // program change, running status
	)
	want := []Message{
		{Status: 0xB0, Data1: 0x63, Data2: 0x00},
		{Status: 0xB0, Data1: 0x62, Data2: 0x51},
		{Status: 0xB0, Data1: 0x06, Data2: 0x00},
		{Status: 0xB0, Data1: 0x26, Data2: 0x01},
		{Status: 0xC0, Data1: 0x05},
		{Status: 0xC0, Data1: 0x06},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages = %+v, want %+v", got, want)
	}
}

func TestParserSkipsSysexAndSystemCommon(t *testing.T) {
	var p Parser
	got := feedAll(&p,
		[]byte{0xB1, 0x07, 0x10},
		[]byte{0xF0, 0x00, 0x00, 0x1A, 0x50, 0xF7},
		[]byte{0x07, 0x11},       // running status cancelled by sysex
		[]byte{0xF2, 0x01, 0x02}, // song position pointer
		[]byte{0x90, 0x32, 0x7F},
	)
	want := []Message{
		{Status: 0xB1, Data1: 0x07, Data2: 0x10},
		{Status: 0x90, Data1: 0x32, Data2: 0x7F},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages = %+v, want %+v", got, want)
	}
	if got[0].Channel() != 1 || got[0].Type() != TypeControlChange {
		t.Fatalf("channel/type = %d/%X", got[0].Channel(), got[0].Type())
	}
}

func TestParserIgnoresLeadingDataBytes(t *testing.T) {
	var p Parser
	if got := feedAll(&p, []byte{0x01, 0x02, 0x03}); len(got) != 0 {
		t.Fatalf("messages = %+v, want none", got)
	}
}
