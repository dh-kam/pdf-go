// Package type1 provides Type1 font eexec and charstring functionality.
package type1

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/errors"
)

const eexecR = uint16(55665)
const charStringR = uint16(4330)
const (
	eexecDiscard = 4
)

func DecryptEexec(data []byte) ([]byte, error) {
	if len(data) <= eexecDiscard {
		return nil, errors.Invalid("eexec_decrypt", fmt.Errorf("data too short"))
	}

	return decryptType1(data, eexecR, eexecDiscard)
}

func EncryptEexec(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}

	// Eexec is a stream cipher; encrypt and decrypt are symmetric.
	result := make([]byte, len(data))
	c1, c2 := uint32(52845), uint32(22719)
	r := uint32(eexecR)

	for i := 0; i < len(data); i++ {
		enc := byte((uint32(data[i]) ^ (r >> 8)) & 0xff)
		result[i] = enc
		r = ((uint32(enc)+r)*c1 + c2) & 0xffff
	}

	return result, nil
}

func DecryptCharString(data []byte) ([]byte, error) {
	return DecryptCharStringWithLenIV(data, 4)
}

func DecryptCharStringWithLenIV(data []byte, lenIV int) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}
	if lenIV == -1 {
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}
	if lenIV < 0 {
		return nil, errors.Invalid("charstring", fmt.Errorf("invalid lenIV: %d", lenIV))
	}
	if lenIV > len(data) {
		return nil, errors.Invalid("charstring", fmt.Errorf("lenIV larger than data length"))
	}

	return decryptType1(data, charStringR, lenIV)
}

func decryptType1(data []byte, key uint16, discard int) ([]byte, error) {
	if len(data) <= discard {
		if len(data) == 0 {
			return nil, errors.Invalid("type1_decrypt", fmt.Errorf("data too short"))
		}
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}

	if discard < 0 {
		discard = 0
	}

	result := make([]byte, 0, len(data)-discard)
	c1, c2 := uint32(52845), uint32(22719)
	r := uint32(key)

	for i := 0; i < len(data); i++ {
		if i < discard {
			r = ((uint32(data[i])+r)*c1 + c2) & 0xffff
			continue
		}

		value := data[i]
		result = append(result, value^byte(r>>8))
		r = ((uint32(value)+r)*c1 + c2) & 0xffff
	}

	return result, nil
}

// CharStringDecoder handles Type1 CharString decoding.
type CharStringDecoder struct {
	data          []byte
	stack         []float64
	pos           int
	subrs         [][]byte
	commands      []Command
	width         float64
	lsb           float64
	depth         int
	othersubrArgs []float64 // args returned by callothersubr for pop
	flexActive    bool      // true when in flex sequence (between othersubr 1 and 0)
	flexCoords    []float64 // accumulated flex coordinates from rmoveto during flex
	countOnly     bool
	commandCount  int
}

func (d *CharStringDecoder) initStack() {
	// Stack slice is initialized by caller (stack-allocated [16]float64 in hot paths)
	// to avoid self-referential struct pointers that force heap escape.
}

func (d *CharStringDecoder) clearStack() {
	if d.stack != nil {
		d.stack = d.stack[:0]
	}
}

func (d *CharStringDecoder) emitCommand(cmd Command) {
	if d.countOnly {
		d.commandCount++
		return
	}
	d.commands = append(d.commands, cmd)
}

func (d *CharStringDecoder) countCommands() int {
	d.initStack()
	for d.pos < len(d.data) {
		cmd, ok, err := d.nextCommandValue()
		if err != nil {
			return 0
		}
		if !ok {
			continue
		}
		d.commandCount++
		if cmd.Type == CmdEndChar || cmd.Type == CmdReturn {
			break
		}
	}
	return d.commandCount
}

// NewCharStringDecoder creates a CharString decoder.
func NewCharStringDecoder(data []byte) *CharStringDecoder {
	return &CharStringDecoder{
		data:  data,
		pos:   0,
		subrs: make([][]byte, 0),
	}
}

func NewCharStringDecoderWithSubrs(data []byte, subrs [][]byte) *CharStringDecoder {
	return &CharStringDecoder{
		data:  data,
		pos:   0,
		subrs: subrs,
	}
}

// Decode decodes a Type1 CharString into commands and tracks width/LSB.
func (d *CharStringDecoder) Decode() ([]Command, error) {
	d.initStack()
	for d.pos < len(d.data) {
		cmd, ok, err := d.nextCommandValue()
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		d.commands = append(d.commands, cmd)
		if cmd.Type == CmdEndChar || cmd.Type == CmdReturn {
			break
		}
	}

	if d.width == 0 {
		d.width = 500
	}

	return d.commands, nil
}

// Width returns the glyph advance width discovered while decoding.
func (d *CharStringDecoder) Width() float64 {
	return d.width
}

// LSB returns the left side bearing discovered while decoding.
func (d *CharStringDecoder) LSB() float64 {
	return d.lsb
}

func (d *CharStringDecoder) nextCommand() (*Command, error) {
	cmd, ok, err := d.nextCommandValue()
	if err != nil || !ok {
		return nil, err
	}
	return &cmd, nil
}

func (d *CharStringDecoder) nextCommandValue() (Command, bool, error) {
	if d.pos >= len(d.data) {
		return Command{}, false, nil
	}

	b0 := d.data[d.pos]
	d.pos++

	if b0 == 12 {
		if d.pos >= len(d.data) {
			return Command{}, false, fmt.Errorf("incomplete escape sequence")
		}
		b1 := d.data[d.pos]
		d.pos++
		return d.readCommand(CommandType(int(b1) + 32))
	}

	if b0 < 32 {
		if b0 == 0 {
			return Command{}, false, nil
		}
		return d.readCommand(CommandType(b0))
	}

	if b0 == 255 {
		if d.pos+4 > len(d.data) {
			return Command{}, false, nil
		}
		val := int32(d.data[d.pos])<<24 | int32(d.data[d.pos+1])<<16 |
			int32(d.data[d.pos+2])<<8 | int32(d.data[d.pos+3])
		d.pos += 4
		d.stack = append(d.stack, float64(val)/65536.0)
		return Command{}, false, nil
	}

	if b0 >= 247 && b0 <= 250 {
		if d.pos >= len(d.data) {
			return Command{}, false, fmt.Errorf("incomplete integer encoding")
		}
		b1 := d.data[d.pos]
		d.pos++
		val := float64((int32(b0)-247)*256 + int32(b1) + 108)
		d.stack = append(d.stack, val)
		return Command{}, false, nil
	}

	if b0 >= 251 && b0 <= 254 {
		if d.pos >= len(d.data) {
			return Command{}, false, nil
		}
		b1 := d.data[d.pos]
		d.pos++
		val := float64(-((int32(b0) - 251) * 256) - int32(b1) - 108)
		d.stack = append(d.stack, val)
		return Command{}, false, nil
	}

	if b0 >= 32 {
		d.stack = append(d.stack, float64(int32(b0)-139))
	}

	return Command{}, false, nil
}

func (d *CharStringDecoder) pop1() (float64, bool) {
	n := len(d.stack)
	if n < 1 {
		return 0, false
	}
	v := d.stack[n-1]
	d.stack = d.stack[:n-1]
	return v, true
}

func (d *CharStringDecoder) pop2() (float64, float64, bool) {
	n := len(d.stack)
	if n < 2 {
		return 0, 0, false
	}
	a, b := d.stack[n-2], d.stack[n-1]
	d.stack = d.stack[:n-2]
	return a, b, true
}

func (d *CharStringDecoder) readCommand(cmd CommandType) (Command, bool, error) {
	switch cmd {
	case CmdHStem, CmdVStem, CmdHStemHM, CmdVStemHM, CmdHintmask, CmdCntrmask:
		d.clearStack()
		return Command{}, false, nil

	case CmdClosePath:
		d.clearStack()
		return Command{Type: cmd}, true, nil

	case CmdReturn:
		return Command{Type: CmdReturn}, true, nil

	case CmdEndChar:
		d.clearStack()
		return Command{Type: cmd}, true, nil

	case CmdDiv:
		a, b, ok := d.pop2()
		if !ok {
			return Command{}, false, nil
		}
		d.stack = append(d.stack, a/b)
		return Command{}, false, nil

	case CmdCallSubr:
		v, ok := d.pop1()
		if !ok {
			return Command{}, false, nil
		}
		idx := int(v)
		if idx >= 0 && idx < len(d.subrs) && d.subrs[idx] != nil {
			if d.depth >= 8 {
				return Command{}, false, nil
			}
			d.depth++
			sub := NewCharStringDecoderWithSubrs(d.subrs[idx], d.subrs)
			sub.depth = d.depth
			sub.stack = d.stack
			sub.width = d.width
			sub.lsb = d.lsb
			sub.othersubrArgs = d.othersubrArgs
			sub.flexActive = d.flexActive
			sub.flexCoords = d.flexCoords
			sub.countOnly = d.countOnly
			subCommands, err := sub.Decode()
			if err != nil {
				d.depth--
				return Command{}, false, nil
			}
			for _, sc := range subCommands {
				if sc.Type == CmdReturn {
					continue
				}
				d.emitCommand(sc)
			}
			d.stack = sub.stack
			d.width = sub.width
			d.lsb = sub.lsb
			d.othersubrArgs = sub.othersubrArgs
			d.flexActive = sub.flexActive
			d.flexCoords = sub.flexCoords
			d.depth--
		}
		return Command{}, false, nil

	case CmdRMoveto:
		dx, dy, ok := d.pop2()
		if !ok {
			return Command{}, false, nil
		}
		if d.flexActive {
			d.flexCoords = append(d.flexCoords, dx, dy)
			return Command{}, false, nil
		}
		if d.countOnly {
			return Command{Type: CmdRMoveto}, true, nil
		}
		return Command{Type: CmdRMoveto, Args: []float64{dx, dy}}, true, nil

	case CmdHMoveto:
		dx, ok := d.pop1()
		if !ok {
			return Command{}, false, nil
		}
		if d.flexActive {
			d.flexCoords = append(d.flexCoords, dx, 0)
			return Command{}, false, nil
		}
		if d.countOnly {
			return Command{Type: CmdRMoveto}, true, nil
		}
		return Command{Type: CmdRMoveto, Args: []float64{dx, 0}}, true, nil

	case CmdVMoveto:
		dy, ok := d.pop1()
		if !ok {
			return Command{}, false, nil
		}
		if d.flexActive {
			d.flexCoords = append(d.flexCoords, 0, dy)
			return Command{}, false, nil
		}
		if d.countOnly {
			return Command{Type: CmdRMoveto}, true, nil
		}
		return Command{Type: CmdRMoveto, Args: []float64{0, dy}}, true, nil

	case CmdRLineto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			d.commandCount += n / 2
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		for i := 0; i+1 < len(args); i += 2 {
			d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[i : i+2]})
		}
		return Command{}, false, nil

	case CmdHlineto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			d.commandCount += n
			return Command{}, false, nil
		}
		args := d.consumeAlternatingHL()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		for i := 0; i < len(args); i += 2 {
			d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[i : i+2]})
		}
		return Command{}, false, nil

	case CmdVlineto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			d.commandCount += n
			return Command{}, false, nil
		}
		args := d.consumeAlternatingVL()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		for i := 0; i < len(args); i += 2 {
			d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[i : i+2]})
		}
		return Command{}, false, nil

	case CmdRRCurveto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			d.commandCount += n / 6
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		for i := 0; i+5 < len(args); i += 6 {
			d.commands = append(d.commands, Command{Type: CmdRRCurveto, Args: args[i : i+6]})
		}
		return Command{}, false, nil

	case CmdRCurveline:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			if n < 8 {
				d.commandCount += n / 2
			} else {
				d.commandCount += 2
			}
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) < 8 {
			fallbackLineCommands(d, args)
			return Command{}, false, nil
		}
		d.commands = append(d.commands, Command{Type: CmdRRCurveto, Args: args[:6]})
		d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[6:8]})
		return Command{}, false, nil

	case CmdRLinecurve:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			if n >= 10 {
				d.commandCount += 3
			} else {
				d.commandCount += n / 2
			}
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) < 8 {
			fallbackLineCommands(d, args)
			return Command{}, false, nil
		}
		if len(args) >= 10 {
			d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[:2]})
			d.commands = append(d.commands, Command{Type: CmdRLineto, Args: args[2:4]})
			d.commands = append(d.commands, Command{Type: CmdRRCurveto, Args: args[4:]})
		} else {
			fallbackLineCommands(d, args)
		}
		return Command{}, false, nil

	case CmdVVCurveto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			if n > 0 {
				i := 0
				if n%4 == 1 {
					i = 1
				}
				d.commandCount += (n - i) / 4
			}
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		i := 0
		dx1Extra := 0.0
		if len(args)%4 == 1 {
			dx1Extra = args[0]
			i = 1
		}
		for i+3 < len(args) {
			dx1 := dx1Extra
			dy1 := args[i]
			dx2 := args[i+1]
			dy2 := args[i+2]
			dy3 := args[i+3]
			d.commands = append(d.commands, Command{
				Type: CmdRRCurveto,
				Args: []float64{dx1, dy1, dx2, dy2, 0, dy3},
			})
			dx1Extra = 0
			i += 4
		}
		return Command{}, false, nil

	case CmdHHCurveto:
		if d.countOnly {
			n := len(d.stack)
			d.clearStack()
			if n > 0 {
				i := 0
				if n%4 == 1 {
					i = 1
				}
				d.commandCount += (n - i) / 4
			}
			return Command{}, false, nil
		}
		args := d.popAll()
		if len(args) == 0 {
			return Command{}, false, nil
		}
		i := 0
		dy1Extra := 0.0
		if len(args)%4 == 1 {
			dy1Extra = args[0]
			i = 1
		}
		for i+3 < len(args) {
			dx1 := args[i]
			dy1 := dy1Extra
			dx2 := args[i+1]
			dy2 := args[i+2]
			dx3 := args[i+3]
			d.commands = append(d.commands, Command{
				Type: CmdRRCurveto,
				Args: []float64{dx1, dy1, dx2, dy2, dx3, 0},
			})
			dy1Extra = 0
			i += 4
		}
		return Command{}, false, nil

	case CmdSbw:
		if len(d.stack) < 4 {
			d.clearStack()
			return Command{}, false, nil
		}
		sbx := d.stack[0]
		sby := d.stack[1]
		wx := d.stack[2]
		d.lsb = sbx
		d.width = wx
		d.clearStack()
		if d.countOnly {
			return Command{Type: CmdRMoveto}, true, nil
		}
		return Command{Type: CmdRMoveto, Args: []float64{sbx, sby}}, true, nil

	case CmdHsbw:
		sbx, wx, ok := d.pop2()
		if !ok {
			return Command{}, false, nil
		}
		d.lsb = sbx
		d.width = wx
		d.clearStack()
		if d.countOnly {
			return Command{Type: CmdRMoveto}, true, nil
		}
		return Command{Type: CmdRMoveto, Args: []float64{sbx, 0}}, true, nil

	case CmdCallothersubr:
		if len(d.stack) < 2 {
			d.clearStack()
			return Command{}, false, nil
		}
		othersubrIdx := int(d.stack[len(d.stack)-1])
		nArgs := int(d.stack[len(d.stack)-2])
		d.stack = d.stack[:len(d.stack)-2]

		if nArgs < 0 {
			nArgs = 0
		}
		if nArgs > len(d.stack) {
			nArgs = len(d.stack)
		}
		var argsBuf [8]float64
		var args []float64
		if nArgs > 0 {
			if nArgs <= len(argsBuf) {
				args = argsBuf[:nArgs]
			} else {
				args = make([]float64, nArgs)
			}
			copy(args, d.stack[len(d.stack)-nArgs:])
			d.stack = d.stack[:len(d.stack)-nArgs]
		}

		switch othersubrIdx {
		case 0:
			d.flexActive = false
			fc := d.flexCoords
			if len(fc) >= 14 {
				if d.countOnly {
					d.commandCount += 2
				} else {
					d.commands = append(d.commands, Command{
						Type: CmdRRCurveto,
						Args: []float64{fc[2], fc[3], fc[4], fc[5], fc[6], fc[7]},
					})
					d.commands = append(d.commands, Command{
						Type: CmdRRCurveto,
						Args: []float64{fc[8], fc[9], fc[10], fc[11], fc[12], fc[13]},
					})
				}
			}
			d.flexCoords = d.flexCoords[:0]
			if len(args) >= 3 {
				d.othersubrArgs = append(d.othersubrArgs[:0], args[1], args[2])
			} else {
				d.othersubrArgs = append(d.othersubrArgs[:0], 0, 0)
			}
		case 1:
			d.flexActive = true
			d.flexCoords = d.flexCoords[:0]
			d.othersubrArgs = d.othersubrArgs[:0]
		case 2:
			d.othersubrArgs = append(d.othersubrArgs[:0], 0)
		case 3:
			if nArgs > 0 {
				d.othersubrArgs = append(d.othersubrArgs[:0], args[0])
			} else {
				d.othersubrArgs = append(d.othersubrArgs[:0], 1)
			}
		default:
			d.othersubrArgs = append(d.othersubrArgs[:0], args...)
		}
		return Command{}, false, nil

	case CmdPop:
		if len(d.othersubrArgs) > 0 {
			val := d.othersubrArgs[0]
			d.othersubrArgs = d.othersubrArgs[1:]
			d.stack = append(d.stack, val)
		} else {
			d.stack = append(d.stack, 0)
		}
		return Command{}, false, nil

	case CmdSeac:
		d.clearStack()
		return Command{Type: CmdEndChar}, true, nil

	case CmdDotSection, CmdVStem3, CmdHStem3, CmdHStem4, CmdVStem4:
		d.clearStack()
		return Command{}, false, nil

	case CmdDup:
		if len(d.stack) > 0 {
			d.stack = append(d.stack, d.stack[len(d.stack)-1])
		}
		return Command{}, false, nil

	case CmdExch:
		if len(d.stack) >= 2 {
			n := len(d.stack)
			d.stack[n-1], d.stack[n-2] = d.stack[n-2], d.stack[n-1]
		}
		return Command{}, false, nil

	case CmdDrop:
		if len(d.stack) > 0 {
			d.stack = d.stack[:len(d.stack)-1]
		}
		return Command{}, false, nil

	case CmdAdd:
		if a, b, ok := d.pop2(); ok {
			d.stack = append(d.stack, a+b)
		}
		return Command{}, false, nil

	case CmdSub:
		if a, b, ok := d.pop2(); ok {
			d.stack = append(d.stack, a-b)
		}
		return Command{}, false, nil

	case CmdMul:
		if a, b, ok := d.pop2(); ok {
			d.stack = append(d.stack, a*b)
		}
		return Command{}, false, nil

	case CmdNeg:
		if len(d.stack) > 0 {
			d.stack[len(d.stack)-1] = -d.stack[len(d.stack)-1]
		}
		return Command{}, false, nil

	case CmdAbs:
		if len(d.stack) > 0 {
			v := d.stack[len(d.stack)-1]
			if v < 0 {
				d.stack[len(d.stack)-1] = -v
			}
		}
		return Command{}, false, nil

	default:
		d.clearStack()
		return Command{}, false, nil
	}
}

func fallbackLineCommands(d *CharStringDecoder, args []float64) {
	if len(args) < 2 {
		return
	}
	for i := 0; i+1 < len(args); i += 2 {
		d.commands = append(d.commands, Command{
			Type: CmdRLineto,
			Args: []float64{args[i], args[i+1]},
		})
	}
}

func (d *CharStringDecoder) pop(n int) []float64 {
	if n <= 0 || len(d.stack) < n {
		return nil
	}
	start := len(d.stack) - n
	args := append([]float64(nil), d.stack[start:]...)
	d.stack = d.stack[:start]
	return args
}

func (d *CharStringDecoder) popAll() []float64 {
	if len(d.stack) == 0 {
		return nil
	}
	args := append([]float64(nil), d.stack...)
	d.stack = d.stack[:0]
	return args
}

func (d *CharStringDecoder) consumeAlternatingHL() []float64 {
	vals := d.stack
	d.stack = d.stack[:0]
	if len(vals) == 0 {
		return nil
	}
	args := make([]float64, 0, len(vals)*2)
	for i := 0; i < len(vals); i++ {
		if i%2 == 0 {
			args = append(args, vals[i], 0)
			continue
		}
		args = append(args, 0, vals[i])
	}
	return args
}

func (d *CharStringDecoder) consumeAlternatingVL() []float64 {
	vals := d.stack
	d.stack = d.stack[:0]
	if len(vals) == 0 {
		return nil
	}
	args := make([]float64, 0, len(vals)*2)
	for i := 0; i < len(vals); i++ {
		if i%2 == 0 {
			args = append(args, 0, vals[i])
		} else {
			args = append(args, vals[i], 0)
		}
	}
	return args
}

// Command represents a Type1 CharString command.
type Command struct {
	Args []float64
	Type CommandType
}

// CommandType represents a Type1 CharString command type.
type CommandType int

// CommandType constants define Type1 CharString operators.
const (
	CmdHStem      CommandType = 1  // hstem
	CmdVStem      CommandType = 3  // vstem
	CmdVMoveto    CommandType = 4  // vmoveto
	CmdRLineto    CommandType = 5  // rlineto
	CmdHlineto    CommandType = 6  // hlineto
	CmdVlineto    CommandType = 7  // vlineto
	CmdRRCurveto  CommandType = 8  // rrcurveto
	CmdClosePath  CommandType = 9  // closepath
	CmdEndChar    CommandType = 14 // endchar
	CmdHStemHM    CommandType = 18 // hstemhm
	CmdHintmask   CommandType = 19 // hintmask
	CmdCntrmask   CommandType = 20 // cntrmask
	CmdRMoveto    CommandType = 21 // rmoveto
	CmdHMoveto    CommandType = 22 // hmoveto
	CmdVStemHM    CommandType = 23 // vstemhm
	CmdRCurveline CommandType = 24 // rcurveline
	CmdRLinecurve CommandType = 25 // rlinecurve
	CmdVVCurveto  CommandType = 26 // vvcurveto
	CmdHHCurveto  CommandType = 27 // hhcurveto
	CmdCallSubr   CommandType = 10 // callsubr
	CmdReturn     CommandType = 11 // return
	CmdEscape     CommandType = 12 // escape: two-byte command follows

	// Escape commands are reported as 32 + sub-code.
	// Type1 escape sub-codes: 0=dotsection, 1=vstem3, 2=hstem3, 6=seac, 7=sbw,
	// 9=abs, 10=add, 11=sub, 12=div, 14=neg, 15=eq, 16=callothersubr, 17=pop,
	// 27=dup, 28=exch, 33=setcurrentpoint
	CmdDotSection    CommandType = 32 // escape 0
	CmdVStem3        CommandType = 33 // escape 1
	CmdHStem3        CommandType = 34 // escape 2
	CmdAnd           CommandType = 35 // escape 3 (Type2/CFF extension)
	CmdOr            CommandType = 36 // escape 4 (Type2/CFF extension)
	CmdNot           CommandType = 37 // escape 5 (Type2/CFF extension)
	CmdSeac          CommandType = 38 // escape 6
	CmdSbw           CommandType = 39 // escape 7
	CmdAbs           CommandType = 41 // escape 9
	CmdAdd           CommandType = 42 // escape 10
	CmdSub           CommandType = 43 // escape 11
	CmdDiv           CommandType = 44 // escape 12
	CmdNeg           CommandType = 46 // escape 14
	CmdEq            CommandType = 47 // escape 15
	CmdCallothersubr CommandType = 48 // escape 16
	CmdPop           CommandType = 49 // escape 17
	CmdDrop          CommandType = 50 // escape 18
	CmdPut           CommandType = 52 // escape 20 (Type2/CFF extension)
	CmdGet           CommandType = 53 // escape 21 (Type2/CFF extension)
	CmdIfelse        CommandType = 54 // escape 22 (Type2/CFF extension)
	CmdRandom        CommandType = 55 // escape 23 (Type2/CFF extension)
	CmdMul           CommandType = 56 // escape 24 (Type2/CFF extension)
	CmdDiv2          CommandType = 57 // escape 25 (Type2/CFF extension)
	CmdDup           CommandType = 59 // escape 27
	CmdExch          CommandType = 60 // escape 28
	CmdHStem4        CommandType = 61 // escape 29
	CmdVStem4        CommandType = 62 // escape 30
	CmdRRoll         CommandType = 63 // escape 31
	CmdHFlex         CommandType = 64 // escape 32
	CmdFlex          CommandType = 65 // escape 33/setcurrentpoint
	CmdHFlex1        CommandType = 66 // escape 34 (Type2/CFF extension)
	CmdFlex1         CommandType = 67 // escape 35 (Type2/CFF extension)
	CmdHsbw          CommandType = 13
)

var CommandTypeNames = map[CommandType]string{
	CmdHStem:      "hstem",
	CmdVStem:      "vstem",
	CmdVMoveto:    "vmoveto",
	CmdRLineto:    "rlineto",
	CmdHlineto:    "hlineto",
	CmdVlineto:    "vlineto",
	CmdRRCurveto:  "rrcurveto",
	CmdClosePath:  "closepath",
	CmdEndChar:    "endchar",
	CmdHStemHM:    "hstemhm",
	CmdHintmask:   "hintmask",
	CmdCntrmask:   "cntrmask",
	CmdRMoveto:    "rmoveto",
	CmdHMoveto:    "hmoveto",
	CmdVStemHM:    "vstemhm",
	CmdRCurveline: "rcurveline",
	CmdRLinecurve: "rlinecurve",
	CmdVVCurveto:  "vvcurveto",
	CmdHHCurveto:  "hhcurveto",
	CmdCallSubr:   "callsubr",
	CmdReturn:     "return",
	CmdSbw:        "sbw",
	CmdHsbw:       "hsbw",
}

func (t CommandType) String() string {
	if name, ok := CommandTypeNames[t]; ok {
		return name
	}
	return fmt.Sprintf("unknown(%d)", t)
}
