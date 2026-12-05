package parser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParserRejectsDeeplyNestedArraysWithoutStackOverflow(t *testing.T) {
	const depth = 2000
	input := strings.Repeat("[", depth) + strings.Repeat("]", depth)
	lexer := NewLexerBytes([]byte(input))
	p := NewParser(lexer, nil)

	_, err := p.ParseObject()
	require.Error(t, err)
	require.Contains(t, err.Error(), "nesting depth")
}

func TestParserRejectsDeeplyNestedDictsWithoutStackOverflow(t *testing.T) {
	const depth = 1000
	input := strings.Repeat("<< /A ", depth) + "1" + strings.Repeat(" >>", depth)
	lexer := NewLexerBytes([]byte(input))
	p := NewParser(lexer, nil)

	_, err := p.ParseObject()
	require.Error(t, err)
	require.Contains(t, err.Error(), "nesting depth")
}
