package nrpn

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/mrechtien/mixgo/internal/midi"
)

func TestMessage(t *testing.T) {
	got := Message(3, 0x04, 0x02, 0x01, 0x7F)
	want := []byte{
		0xB3, 0x63, 0x04,
		0xB3, 0x62, 0x02,
		0xB3, 0x06, 0x01,
		0xB3, 0x26, 0x7F,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("Message = % X, want % X", got, want)
	}
}

func TestMessageMasksChannel(t *testing.T) {
	got := Message(0xFF, 0, 0, 0, 0)
	if got[0] != 0xBF {
		t.Fatalf("status = %X, want BF", got[0])
	}
}

func TestGetMatchesCQSpec(t *testing.T) {
	// CQ MIDI protocol 2.6: "Ip1 to LR, Level" get request.
	want := []byte{0xB0, 0x63, 0x40, 0xB0, 0x62, 0x00, 0xB0, 0x60, 0x7F}
	if got := Get(0, 0x40, 0x00); !bytes.Equal(got, want) {
		t.Fatalf("Get = % X, want % X", got, want)
	}
}

func TestIncrementDecrement(t *testing.T) {
	if got, want := Increment(0, 0x00, 0x02, 0), []byte{0xB0, 0x63, 0x00, 0xB0, 0x62, 0x02, 0xB0, 0x60, 0x00}; !bytes.Equal(got, want) {
		t.Fatalf("Increment = % X, want % X", got, want)
	}
	if got, want := Decrement(0, 0x40, 0x00, 0), []byte{0xB0, 0x63, 0x40, 0xB0, 0x62, 0x00, 0xB0, 0x61, 0x00}; !bytes.Equal(got, want) {
		t.Fatalf("Decrement = % X, want % X", got, want)
	}
}

func decodeAll(t *testing.T, data []byte) []Event {
	t.Helper()
	var (
		parser  midi.Parser
		decoder Decoder
		events  []Event
	)
	parser.Feed(data, func(m midi.Message) {
		decoder.Feed(m, func(e Event) { events = append(events, e) })
	})
	return events
}

func TestDecoderRoundTrip(t *testing.T) {
	data := append(Message(0, 0x00, 0x44, 0x00, 0x01), Message(0, 0x4F, 0x20, 0x0F, 0x40)...)
	data = append(data, Increment(0, 0x00, 0x02, 0x00)...)
	got := decodeAll(t, data)
	want := []Event{
		{Kind: EventValue, MSB: 0x00, LSB: 0x44, Coarse: 0x00, Fine: 0x01},
		{Kind: EventValue, MSB: 0x4F, LSB: 0x20, Coarse: 0x0F, Fine: 0x40},
		{Kind: EventIncrement, MSB: 0x00, LSB: 0x02, Fine: 0x00},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	if v := got[1].Value(); v != 0x0F<<7|0x40 {
		t.Fatalf("Value = %d", v)
	}
}

func TestDecoderRunningStatusAndChannels(t *testing.T) {
	// Running status on channel 1, interleaved with a parameter on channel 2.
	data := []byte{
		0xB0, 0x63, 0x04, 0x62, 0x01,
		0xB1, 0x63, 0x00, 0x62, 0x05, 0x06, 0x00, 0x26, 0x01,
		0xB0, 0x06, 0x00, 0x26, 0x00,
	}
	got := decodeAll(t, data)
	want := []Event{
		{Kind: EventValue, Channel: 1, MSB: 0x00, LSB: 0x05, Fine: 0x01},
		{Kind: EventValue, Channel: 0, MSB: 0x04, LSB: 0x01, Fine: 0x00},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
}

func TestDecoderRequiresParameter(t *testing.T) {
	got := decodeAll(t, []byte{
		0xB0, 0x06, 0x00, 0xB0, 0x26, 0x01, // no parameter selected
		0xB0, 0x63, 0x00, 0xB0, 0x26, 0x01, // LSB missing
		0xB0, 0x62, 0x00, 0xB0, 0x65, 0x00, 0xB0, 0x26, 0x01, // deselected by RPN
	})
	if len(got) != 0 {
		t.Fatalf("events = %+v, want none", got)
	}
}
