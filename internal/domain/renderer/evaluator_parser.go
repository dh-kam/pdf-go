package renderer

import (
	"fmt"
	"io"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/parser"
)

// parseOperators parses PDF operators from binary stream data.
func (e *Evaluator) parseOperators(data []byte) error {
	if e.recordOperators && e.operators == nil {
		e.operators = make([]Operator, 0, operatorCapacityHint(data))
	}
	return e.parseOperatorsWithHandlerMode(data, func(op Operator) {
		if e.recordOperators {
			e.operators = append(e.operators, op)
		}
		if err := e.executeOperator(op); err != nil {
			// Keep rendering even if a single operator is malformed.
			return
		}
	}, e.recordOperators)
}

func (e *Evaluator) parseOperatorsOnly(data []byte) ([]Operator, error) {
	ops := make([]Operator, 0, operatorCapacityHint(data))
	err := e.parseOperatorsWithHandler(data, func(op Operator) {
		ops = append(ops, op)
	})
	if err != nil {
		return nil, err
	}
	return ops, nil
}

func operatorCapacityHint(data []byte) int {
	const (
		minOperatorCapacity = 64
		maxOperatorCapacity = 262144
		bytesPerOperator    = 8
	)
	if estimated := estimateContentOperatorCount(data); estimated > 0 {
		hint := estimated + operatorCapacitySlack(estimated)
		if hint < minOperatorCapacity {
			return minOperatorCapacity
		}
		if hint > maxOperatorCapacity {
			return maxOperatorCapacity
		}
		return hint
	}
	dataLen := len(data)
	if dataLen <= 0 {
		return minOperatorCapacity
	}
	hint := dataLen / bytesPerOperator
	if hint < minOperatorCapacity {
		return minOperatorCapacity
	}
	if hint > maxOperatorCapacity {
		return maxOperatorCapacity
	}
	return hint
}

func operatorCapacitySlack(estimated int) int {
	switch {
	case estimated >= 4096:
		return estimated/128 + 128
	case estimated >= 1024:
		return estimated/16 + 64
	default:
		return estimated/4 + 64
	}
}

func estimateContentOperatorCount(data []byte) int {
	count := 0
	for i := 0; i < len(data); {
		i = skipContentWhitespace(data, i)
		if i >= len(data) {
			break
		}

		switch data[i] {
		case '%':
			i = skipContentComment(data, i+1)
			continue
		case '(':
			i = skipContentLiteralString(data, i+1)
			continue
		case '<':
			if i+1 < len(data) && data[i+1] == '<' {
				i += 2
				continue
			}
			i = skipContentHexString(data, i+1)
			continue
		case '/':
			i = skipContentRegularToken(data, i+1)
			continue
		}

		if isContentDelimiter(data[i]) {
			i++
			continue
		}

		start := i
		i = skipContentRegularToken(data, i)
		token := data[start:i]
		switch contentOperatorTokenKind(token) {
		case contentOperatorTokenNormal:
			count++
		case contentOperatorTokenInlineImage:
			count++
			i = skipInlineImageDataForOperatorHint(data, i)
		}
	}
	return count
}

const (
	contentOperatorTokenNone = iota
	contentOperatorTokenNormal
	contentOperatorTokenInlineImage
)

func contentOperatorTokenKind(token []byte) int {
	switch len(token) {
	case 1:
		switch token[0] {
		case '"', '\'', 'B', 'F', 'G', 'J', 'K', 'M', 'Q', 'S', 'W', 'b', 'c', 'd', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'q', 's', 'v', 'w', 'y':
			return contentOperatorTokenNormal
		}
	case 2:
		switch string(token) {
		case "BI":
			return contentOperatorTokenInlineImage
		case "BT", "BX", "CS", "DP", "Do", "EI", "ET", "EX", "ID", "MP", "RG", "SC", "TD", "TJ", "TL", "Tc", "Td", "Tf", "Tj", "Tm", "Tr", "Ts", "Tw", "Tz", "W*", "b*", "cm", "cs", "d0", "d1", "f*", "re", "rg", "ri", "sc", "sh":
			return contentOperatorTokenNormal
		}
	case 3:
		switch string(token) {
		case "BDC", "BMC", "EMC", "SCN", "scn":
			return contentOperatorTokenNormal
		}
	}
	return contentOperatorTokenNone
}

func skipInlineImageDataForOperatorHint(data []byte, start int) int {
	idEnd := findContentOperatorTokenEnd(data, start, []byte("ID"))
	if idEnd < 0 {
		return len(data)
	}
	imageStart := skipInlineImageLeadingWhitespace(data, idEnd)
	end, err := findInlineImageEndOffset(data, imageStart)
	if err != nil {
		return len(data)
	}
	return end + 2
}

func findContentOperatorTokenEnd(data []byte, start int, want []byte) int {
	for i := start; i < len(data); {
		i = skipContentWhitespace(data, i)
		if i >= len(data) {
			return -1
		}
		switch data[i] {
		case '%':
			i = skipContentComment(data, i+1)
			continue
		case '(':
			i = skipContentLiteralString(data, i+1)
			continue
		case '<':
			if i+1 < len(data) && data[i+1] == '<' {
				i += 2
				continue
			}
			i = skipContentHexString(data, i+1)
			continue
		case '/':
			i = skipContentRegularToken(data, i+1)
			continue
		}
		if isContentDelimiter(data[i]) {
			i++
			continue
		}
		tokenStart := i
		i = skipContentRegularToken(data, i)
		if contentTokenEqual(data[tokenStart:i], want) {
			return i
		}
	}
	return -1
}

func contentTokenEqual(got []byte, want []byte) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func skipContentWhitespace(data []byte, i int) int {
	for i < len(data) && isContentWhitespace(data[i]) {
		i++
	}
	return i
}

func skipContentComment(data []byte, i int) int {
	for i < len(data) && data[i] != '\n' && data[i] != '\r' {
		i++
	}
	return i
}

func skipContentLiteralString(data []byte, i int) int {
	depth := 1
	for i < len(data) && depth > 0 {
		switch data[i] {
		case '\\':
			i += 2
			continue
		case '(':
			depth++
		case ')':
			depth--
		}
		i++
	}
	return i
}

func skipContentHexString(data []byte, i int) int {
	for i < len(data) && data[i] != '>' {
		i++
	}
	if i < len(data) {
		i++
	}
	return i
}

func skipContentRegularToken(data []byte, i int) int {
	for i < len(data) && !isContentWhitespace(data[i]) && !isContentDelimiter(data[i]) {
		i++
	}
	return i
}

func isContentWhitespace(b byte) bool {
	switch b {
	case 0x00, 0x09, 0x0A, 0x0C, 0x0D, 0x20:
		return true
	default:
		return false
	}
}

func isContentDelimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	default:
		return false
	}
}

func (e *Evaluator) parseOperatorsWithHandler(data []byte, handler func(op Operator)) error {
	return e.parseOperatorsWithHandlerMode(data, handler, true)
}

func (e *Evaluator) parseOperatorsForImmediateExecution(data []byte, handler func(op Operator)) error {
	return e.parseOperatorsWithHandlerMode(data, handler, false)
}

func (e *Evaluator) parseOperatorsWithHandlerMode(data []byte, handler func(op Operator), copyOperands bool) error {
	// Create lexer and pooled content-stream parser for the content stream.
	// In immediate execution mode (!copyOperands), operands are allocated from
	// the parser's ephemeral arena and reset after each operator executes.
	lexer := parser.NewLexerBytesNoNumberValue(data)
	p := parser.AcquireContentStreamParser(lexer, e.xref, !copyOperands)
	defer p.Release()
	operands := make([]entity.Object, 0, 8)
	opIndex := 0

	for {
		// Flush parser-buffered operands (e.g. non-reference "num num <op>" sequences)
		// before looking ahead to the next operator token.
		if p.HasBufferedObject() {
			obj, err := p.ParseObject()
			if err != nil {
				if err == io.EOF {
					break
				}
				// Recover from malformed operands by consuming one token and continuing.
				if _, skipErr := lexer.NextToken(); skipErr == nil {
					continue
				}
				return err
			}
			operands = append(operands, obj)
			continue
		}

		token, err := lexer.Peek()
		if err != nil {
			if err == io.EOF {
				break
			}
			return err
		}

		if token.Type == parser.TokenEOF {
			break
		}

		// In PDF content streams, operands come before operators.
		if token.Type == parser.TokenKeyword && isContentOperatorKeyword(token.Value) {
			if token.Value == "BI" {
				_, err := lexer.NextToken()
				if err != nil {
					return err
				}
				operands = operands[:0]
				if !copyOperands {
					p.ResetEphemeralOperands()
					p.SetEphemeralOperands(false)
				}
				op, next, ok, err := e.parseInlineImageOperatorFromLexer(lexer, p, data)
				if err != nil {
					return err
				}
				if ok {
					op.DebugIndex = opIndex
					opIndex++
					handler(op)
				}
				if next >= len(data) {
					return nil
				}
				// Continue the same handler after EI so cached/preparsed streams
				// keep trailing operators such as the Q that balances a BI-time q.
				data = data[next:]
				lexer.ResetBytesNoNumberValue(data)
				p.ResetForContentStream(lexer)
				if !copyOperands {
					p.SetEphemeralOperands(true)
				}
				continue
			}

			_, err := lexer.NextToken()
			if err != nil {
				return err
			}
			opOperands := operands
			if copyOperands {
				opOperands = append([]entity.Object(nil), operands...)
			}
			// Create operator
			op := Operator{
				Opcode:     token.Value,
				Operands:   opOperands,
				DebugIndex: opIndex,
			}
			opIndex++
			handler(op)
			operands = operands[:0]
			if !copyOperands {
				p.ResetEphemeralOperands()
			}
			continue
		}

		obj, err := p.ParseObject()
		if err != nil {
			if err == io.EOF {
				break
			}
			// Recover from malformed operands by consuming one token and continuing.
			if _, skipErr := lexer.NextToken(); skipErr == nil {
				continue
			}
			return err
		}
		operands = append(operands, obj)
	}

	return nil
}

func (e *Evaluator) parseInlineImageFromLexer(lexer *parser.Lexer, p *parser.Parser, data []byte) error {
	op, next, ok, err := e.parseInlineImageOperatorFromLexer(lexer, p, data)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := e.executeInlineImageOperator(op); err != nil {
		return e.skipInlineImageAndContinue(data, next)
	}
	return e.parseOperators(data[next:])
}

func (e *Evaluator) parseInlineImageOperatorFromLexer(lexer *parser.Lexer, p *parser.Parser, data []byte) (Operator, int, bool, error) {
	op := Operator{Opcode: "BI"}
	dict := entity.NewDict()

	searchFrom := lexer.Pos()

	// Parse inline image dictionary: /Key value pairs until ID token.
	for {
		tok, err := lexer.Peek()
		if err != nil {
			next := e.findInlineImageRecoveryOffset(data, searchFrom)
			return op, next, false, nil
		}

		if tok.Type == parser.TokenEOF {
			next := e.findInlineImageRecoveryOffset(data, searchFrom)
			return op, next, false, nil
		}

		if tok.Type == parser.TokenKeyword && tok.Value == "ID" {
			if _, err := lexer.NextToken(); err != nil {
				next := e.findInlineImageRecoveryOffset(data, searchFrom)
				return op, next, false, nil
			}
			searchFrom = lexer.Pos()
			break
		}

		keyToken, err := lexer.NextToken()
		if err != nil {
			next := e.findInlineImageRecoveryOffset(data, searchFrom)
			return op, next, false, nil
		}
		if keyToken.Type != parser.TokenKeyword {
			next := e.findInlineImageRecoveryOffset(data, searchFrom)
			return op, next, false, nil
		}

		key := "/" + keyToken.Value
		value, err := p.ParseObject()
		if err != nil {
			next := e.findInlineImageRecoveryOffset(data, searchFrom)
			return op, next, false, nil
		}
		dict.Set(entity.Name(key), value)
	}

	// Parse image data bytes until EI token boundary.
	start := searchFrom
	if start < 0 || start >= len(data) {
		next := e.findInlineImageRecoveryOffset(data, searchFrom)
		return op, next, false, nil
	}

	start = skipInlineImageLeadingWhitespace(data, start)
	if start >= len(data) {
		next := e.findInlineImageRecoveryOffset(data, searchFrom)
		return op, next, false, nil
	}

	end, err := findInlineImageEndOffset(data, start)
	if err != nil {
		next := e.findInlineImageRecoveryOffset(data, searchFrom)
		return op, next, false, nil
	}

	imageData := make([]byte, end-start)
	copy(imageData, data[start:end])

	op.InlineImage = &InlineImageOperator{
		Dict: dict,
		Data: imageData,
	}
	return op, end + 2, true, nil
}

func (e *Evaluator) findInlineImageRecoveryOffset(data []byte, searchFrom int) int {
	if searchFrom < 0 {
		searchFrom = 0
	}
	if searchFrom >= len(data) {
		return len(data)
	}
	end, err := findInlineImageEndOffset(data, searchFrom)
	if err != nil {
		return len(data)
	}
	return end + 2
}

func (e *Evaluator) skipInlineImageAndContinue(data []byte, searchFrom int) error {
	if searchFrom < 0 {
		searchFrom = 0
	}
	if searchFrom >= len(data) {
		e.resetInlineImageState()
		return nil
	}

	end, err := findInlineImageEndOffset(data, searchFrom)
	if err != nil {
		e.resetInlineImageState()
		return nil
	}

	e.resetInlineImageState()
	return e.parseOperators(data[end+2:])
}

func (e *Evaluator) resetInlineImageState() {
	e.inInlineImage = false
	e.inlineImageDict = nil
	e.inlineImageData = nil
}

func skipInlineImageLeadingWhitespace(data []byte, start int) int {
	for start < len(data) {
		switch data[start] {
		case 0x00, 0x09, 0x0A, 0x0C, 0x0D, 0x20:
			start++
		default:
			return start
		}
	}
	return start
}

func isInlineImageTokenBoundary(b byte) bool {
	if b == 0x00 || b == 0x09 || b == 0x0A || b == 0x0C || b == 0x0D || b == 0x20 {
		return true
	}

	switch b {
	case '(', ')', '<', '>', '[', ']', '/', '%':
		return true
	default:
		return false
	}
}

func findInlineImageEndOffset(data []byte, start int) (int, error) {
	for i := start; i+1 < len(data); i++ {
		if data[i] != 'E' || data[i+1] != 'I' {
			continue
		}

		if i > 0 && !isInlineImageTokenBoundary(data[i-1]) {
			continue
		}
		if i+2 < len(data) && !isInlineImageTokenBoundary(data[i+2]) {
			continue
		}

		return i, nil
	}

	return 0, fmt.Errorf("inline image missing EI")
}
