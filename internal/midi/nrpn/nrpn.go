// Package nrpn builds and decodes MIDI NRPN message sequences.
package nrpn

import "github.com/mrechtien/mixgo/internal/midi"

// Controller numbers used by NRPN sequences.
const (
	ccParamMSB     = 0x63
	ccParamLSB     = 0x62
	ccDataMSB      = 0x06
	ccDataLSB      = 0x26
	ccIncrement    = 0x60
	ccDecrement    = 0x61
	ccRPNParamLSB  = 0x64
	ccRPNParamMSB  = 0x65
	getRequestByte = 0x7F
)

// Message returns a 12 byte NRPN sequence:
//
//	CC 0x63 msb, CC 0x62 lsb, CC 0x06 coarse, CC 0x26 fine
//
// channel is zero based (0-15).
func Message(channel, msb, lsb, coarse, fine uint8) []byte {
	status := status(channel)
	return []byte{
		status, ccParamMSB, msb,
		status, ccParamLSB, lsb,
		status, ccDataMSB, coarse,
		status, ccDataLSB, fine,
	}
}

// Increment returns a 9 byte NRPN data increment sequence:
//
//	CC 0x63 msb, CC 0x62 lsb, CC 0x60 value
func Increment(channel, msb, lsb, value uint8) []byte {
	return paramWith(channel, msb, lsb, ccIncrement, value)
}

// Decrement returns a 9 byte NRPN data decrement sequence:
//
//	CC 0x63 msb, CC 0x62 lsb, CC 0x61 value
func Decrement(channel, msb, lsb, value uint8) []byte {
	return paramWith(channel, msb, lsb, ccDecrement, value)
}

// Get returns the Allen & Heath "get" request for a parameter: a data
// increment with value 0x7F. The console answers with a full NRPN value
// message for the parameter.
func Get(channel, msb, lsb uint8) []byte {
	return Increment(channel, msb, lsb, getRequestByte)
}

func paramWith(channel, msb, lsb, cc, value uint8) []byte {
	status := status(channel)
	return []byte{
		status, ccParamMSB, msb,
		status, ccParamLSB, lsb,
		status, cc, value & 0x7F,
	}
}

func status(channel uint8) uint8 { return midi.TypeControlChange | (channel & 0x0F) }

// EventKind describes a decoded NRPN event.
type EventKind uint8

const (
	// EventValue is an absolute value (CC 0x06 / CC 0x26).
	EventValue EventKind = iota
	// EventIncrement is a data increment (CC 0x60).
	EventIncrement
	// EventDecrement is a data decrement (CC 0x61).
	EventDecrement
)

// Event is a decoded NRPN parameter event.
type Event struct {
	Kind    EventKind
	Channel uint8
	MSB     uint8
	LSB     uint8
	// Coarse and Fine hold the data entry bytes of an EventValue. For
	// increment and decrement events Fine holds the CC value.
	Coarse uint8
	Fine   uint8
}

// Value returns the 14 bit value (Coarse<<7 | Fine).
func (e Event) Value() uint16 { return uint16(e.Coarse)<<7 | uint16(e.Fine) }

type channelState struct {
	msb, lsb       uint8
	hasMSB, hasLSB bool
	coarse         uint8
}

// Decoder turns control change messages into NRPN events. It tracks the
// selected parameter per channel. An absolute value event is emitted when the
// data entry LSB (CC 0x26) arrives, using the most recent data entry MSB
// (CC 0x06). The zero value is ready to use. A Decoder is not safe for
// concurrent use.
type Decoder struct {
	channels [16]channelState
}

// Feed processes one MIDI message. Messages other than control changes are
// ignored.
func (d *Decoder) Feed(msg midi.Message, emit func(Event)) {
	if msg.Type() != midi.TypeControlChange {
		return
	}
	ch := msg.Channel()
	st := &d.channels[ch]
	switch msg.Data1 {
	case ccParamMSB:
		st.msb, st.hasMSB = msg.Data2, true
		st.hasLSB = false
		st.coarse = 0
	case ccParamLSB:
		st.lsb, st.hasLSB = msg.Data2, true
		st.coarse = 0
	case ccRPNParamMSB, ccRPNParamLSB:
		// An RPN selection deselects the NRPN parameter.
		st.hasMSB, st.hasLSB = false, false
	case ccDataMSB:
		st.coarse = msg.Data2
	case ccDataLSB:
		if st.hasMSB && st.hasLSB {
			emit(Event{Kind: EventValue, Channel: ch, MSB: st.msb, LSB: st.lsb, Coarse: st.coarse, Fine: msg.Data2})
		}
	case ccIncrement, ccDecrement:
		if st.hasMSB && st.hasLSB {
			kind := EventIncrement
			if msg.Data1 == ccDecrement {
				kind = EventDecrement
			}
			emit(Event{Kind: kind, Channel: ch, MSB: st.msb, LSB: st.lsb, Fine: msg.Data2})
		}
	}
}
