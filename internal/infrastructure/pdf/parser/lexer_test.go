package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestLexer_SkipsWhitespaceAndComments(t *testing.T) {
	lexer := NewLexer(strings.NewReader("  \t\n% comment\n123"))
	token, err := lexer.NextToken()
	require.NoError(t, err)
	require.Equal(t, TokenNumber, token.Type)
	assert.Equal(t, "123", token.Value)
	assert.Greater(t, token.Pos, 0)
}

func TestLexer_PeekReturnsBufferedToken(t *testing.T) {
	lexer := NewLexer(strings.NewReader("10 20"))

	peeked, err := lexer.Peek()
	require.NoError(t, err)
	assert.Equal(t, TokenNumber, peeked.Type)
	assert.Equal(t, "10", peeked.Value)

	token, err := lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, peeked.Type, token.Type)
	assert.Equal(t, peeked.Value, token.Value)
}

func TestLexer_NextToken_Structures(t *testing.T) {
	lexer := NewLexerBytes([]byte("<< /Type /Page >> [1 (a\\n) <4142> ]"))

	token, err := lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenDictStart, token.Type)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenKeyword, token.Type)
	assert.Equal(t, "Type", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenKeyword, token.Type)
	assert.Equal(t, "Page", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenDictEnd, token.Type)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenArrayStart, token.Type)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenNumber, token.Type)
	assert.Equal(t, "1", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenString, token.Type)
	assert.Equal(t, "a\n", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenHexString, token.Type)
	assert.Equal(t, "4142", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenArrayEnd, token.Type)
}

func TestLexer_UnsupportedNumberAndEOF(t *testing.T) {
	lexer := NewLexerBytes([]byte("+"))
	token, err := lexer.NextToken()
	require.Error(t, err)
	assert.Equal(t, "invalid number at position 0", err.Error())

	assert.Equal(t, Token{}, token)
}

func TestLexer_LeadingDotRealNumber(t *testing.T) {
	lexer := NewLexerBytes([]byte(".75 -.5"))

	token, err := lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenReal, token.Type)
	assert.Equal(t, ".75", token.Value)

	token, err = lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenReal, token.Type)
	assert.Equal(t, "-.5", token.Value)
}

func TestLexer_Helpers(t *testing.T) {
	assert.True(t, isHexDigit('A'))
	assert.True(t, isHexDigit('f'))
	assert.False(t, isHexDigit('Z'))
	assert.Equal(t, byte(0x0B), hexDecode('0', 'B'))
	assert.Equal(t, byte(13), octalDecode([]byte("15")))
}

func TestLexer_StrayDelimitersAdvanceWithoutInfiniteLoop(t *testing.T) {
	lexer := NewLexerBytes([]byte(") { } BT"))
	expected := []string{")", "{", "}", "BT"}
	for _, want := range expected {
		tok, err := lexer.NextToken()
		require.NoError(t, err)
		assert.Equal(t, TokenKeyword, tok.Type)
		assert.Equal(t, want, tok.Value)
	}
	eof, err := lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenEOF, eof.Type)
}

func TestLexer_NULIsPDFWhitespace(t *testing.T) {
	// ISO 32000-1 §7.2.2 Table 1 & Poppler Lexer.cc:45-48 treat 0x00 as whitespace.
	p := NewParser(NewLexerBytes([]byte("<< /ColorSpace [/Indexed /DeviceRGB 0 <000000>]\x00 /BitsPerComponent 8 >>")), nil)
	obj, err := p.ParseObject()
	require.NoError(t, err)
	dict, ok := obj.(*entity.Dict)
	require.True(t, ok)
	bpc, ok := dict.Get(entity.Name("BitsPerComponent")).(*entity.Integer)
	require.True(t, ok)
	assert.Equal(t, int64(8), bpc.Value())
}

func TestLexer_LiteralStringIgnoresUnknownBackslashEscape(t *testing.T) {
	// ISO 32000-1 §7.3.4.2 & Poppler Lexer.cc:325-335: unknown \x emits x literally.
	lexer := NewLexerBytes([]byte(`(1.\ Strip\ the\ cable\ \/\ \(M\))`))
	tok, err := lexer.NextToken()
	require.NoError(t, err)
	assert.Equal(t, TokenString, tok.Type)
	assert.Equal(t, "1. Strip the cable / (M)", tok.Value)
}
