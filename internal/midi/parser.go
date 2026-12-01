// Package midi decodes raw MIDI byte streams into channel voice messages.
package midi

// Message is a MIDI channel voice message. Data2 is zero for messages with a
// single data byte (program change, channel pressure).
type Message struct {
	Status uint8
	Data1  uint8
	Data2  uint8
}

// Type returns the message type nibble (0x80, 0x90, ... 0xE0).
func (m Message) Type() uint8 { return m.Status & 0xF0 }

// Channel returns the zero based MIDI channel.
func (m Message) Channel() uint8 { return m.Status & 0x0F }

// Message type constants.
const (
	TypeNoteOff         uint8 = 0x80
	TypeNoteOn          uint8 = 0x90
	TypeControlChange   uint8 = 0xB0
	TypeProgramChange   uint8 = 0xC0
	TypeChannelPressure uint8 = 0xD0
)

// Parser is a streaming MIDI parser. It accepts arbitrarily fragmented input,
// supports running status, skips system exclusive data and ignores realtime
// and system common messages. The zero value is ready to use. A Parser is not
// safe for concurrent use.
type Parser struct {
	running uint8 // current running status, 0 if none
	need    int   // number of data bytes for running
	data    [2]uint8
	n       int
	sysex   bool
}

// Feed parses data and calls emit for every complete channel voice message.
func (p *Parser) Feed(data []byte, emit func(Message)) {
	for _, b := range data {
		switch {
		case b >= 0xF8:
			// Realtime messages may appear anywhere and do not affect state.
		case b == 0xF0:
			p.sysex = true
			p.reset()
		case b == 0xF7:
			p.sysex = false
		case b >= 0xF1:
			// System common: cancels running status; its data bytes are
			// dropped because no running status is active.
			p.sysex = false
			p.reset()
		case b >= 0x80:
			p.sysex = false
			p.running = b
			p.n = 0
			p.need = dataLength(b)
		default:
			if p.sysex || p.running == 0 {
				continue
			}
			p.data[p.n] = b
			p.n++
			if p.n == p.need {
				p.n = 0
				msg := Message{Status: p.running, Data1: p.data[0]}
				if p.need == 2 {
					msg.Data2 = p.data[1]
				}
				emit(msg)
			}
		}
	}
}

func (p *Parser) reset() {
	p.running = 0
	p.need = 0
	p.n = 0
}

func dataLength(status uint8) int {
	switch status & 0xF0 {
	case TypeProgramChange, TypeChannelPressure:
		return 1
	default:
		return 2
	}
}
