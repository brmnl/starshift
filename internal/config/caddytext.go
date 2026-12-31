package config

import (
	"strconv"
	"unicode"
	"unicode/utf8"
)

// A brace of Caddyfile text is a word "{" or "}" that Caddy reads as the
// opening or the end of a block (ING-013). The scan below reads the text
// as the lexer of Caddy does (F-980 to F-984): words are separated by
// white space, a carriage return outside quotes is skipped, a word that
// starts with a double quote ends at the next double quote that no
// backslash escapes, a word that starts with a backtick ends at the next
// backtick, and a "#" at the start of a word begins a comment that ends
// with the line. A word inside quotes or a comment is never a brace.
//
// The scan never refuses text that Caddy reads as balanced. Where Caddy
// reads a construct in a way that is not certain here, it lets the text
// pass: a heredoc, a backslash outside quotes at the start of a word or
// before white space or the end of the text (versions of Caddy read these
// differently, F-983), a quote that does not end in the text, and a
// quoted word "{" or "}", which older versions of Caddy read as a brace.
// A brace "}" that ends no open block before such a construct is still
// reported, because the text before it is read with certainty.

// braceFault is a brace of Caddyfile text that does not balance.
type braceFault struct {
	// line is the line of the text that holds the brace, from 1.
	line int
	// opening is true for a brace "{" whose block does not end in the
	// text, and false for a brace "}" that ends no open block.
	opening bool
}

// String states the fault for the message of a diagnostic.
func (f braceFault) String() string {
	if f.opening {
		return "the brace { on line " + strconv.Itoa(f.line) + " of the text opens a block that does not end in the text"
	}
	return "the brace } on line " + strconv.Itoa(f.line) + " of the text ends no open block"
}

// braceScan holds the state of the scan of one text.
type braceScan struct {
	text string
	// line is the line of the text at the current position, from 1.
	line int
	// open holds the lines of the braces "{" whose block has not ended.
	open []int
	// word counts the characters of the current word outside quotes;
	// first and second are its first two characters, and wordLine is the
	// line on which it started.
	word          int
	first, second rune
	wordLine      int
}

// unbalancedBrace returns the first brace of text that does not balance
// and true. It returns false when the braces balance and when the text
// holds a construct that is not read with certainty. Its time and memory
// grow with the length of the text and with nothing else.
func unbalancedBrace(text string) (braceFault, bool) {
	s := braceScan{text: text, line: 1}
	var comment bool
	for i := 0; i < len(text); {
		c, size := utf8.DecodeRuneInString(text[i:])
		i += size
		switch {
		case comment:
			if c == '\n' {
				comment = false
				s.line++
			}
			continue
		case c == '"' && s.word == 0:
			end, ok := s.quoted(i, '"', true)
			if !ok {
				return braceFault{}, false
			}
			i = end
			continue
		case c == '`' && s.word == 0:
			end, ok := s.quoted(i, '`', false)
			if !ok {
				return braceFault{}, false
			}
			i = end
			continue
		case c == '\\':
			next, _ := utf8.DecodeRuneInString(text[i:])
			if s.word == 0 || i == len(text) || unicode.IsSpace(next) {
				return braceFault{}, false
			}
		case c == '\r':
			continue
		case unicode.IsSpace(c):
			if fault, found, certain := s.endWord(); !certain || found {
				return fault, found
			}
			if c == '\n' {
				s.line++
			}
			continue
		case c == '#' && s.word == 0:
			comment = true
			continue
		}
		switch s.word {
		case 0:
			s.wordLine = s.line
			s.first = c
		case 1:
			s.second = c
		}
		s.word++
	}
	if fault, found, certain := s.endWord(); !certain || found {
		return fault, found
	}
	if len(s.open) > 0 {
		return braceFault{line: s.open[0], opening: true}, true
	}
	return braceFault{}, false
}

// quoted reads a quoted word whose first character after the quote is at
// start, and returns the position after its closing quote. With escapes,
// a backslash takes the character after it into the word. It returns
// false for a word that does not end in the text and for a word that is
// a single brace.
func (s *braceScan) quoted(start int, quote rune, escapes bool) (int, bool) {
	var length int
	var only rune
	escaped := false
	for i := start; i < len(s.text); {
		c, size := utf8.DecodeRuneInString(s.text[i:])
		i += size
		if c == '\n' {
			s.line++
		}
		switch {
		case escaped:
			escaped = false
		case escapes && c == '\\':
			escaped = true
			length++
			continue
		case c == quote:
			if length == 1 && (only == '{' || only == '}') {
				return 0, false
			}
			return i, true
		}
		if length == 0 {
			only = c
		}
		length++
	}
	return 0, false
}

// endWord ends the current word outside quotes. It returns a brace "}"
// that ends no open block with found, and false for certain when the
// word opens a heredoc or may open one.
func (s *braceScan) endWord() (fault braceFault, found, certain bool) {
	word, first, second := s.word, s.first, s.second
	s.word = 0
	switch {
	case word >= 2 && first == '<' && second == '<':
		return braceFault{}, false, false
	case word != 1:
	case first == '{':
		s.open = append(s.open, s.wordLine)
	case first == '}':
		if len(s.open) == 0 {
			return braceFault{line: s.wordLine}, true, true
		}
		s.open = s.open[:len(s.open)-1]
	}
	return braceFault{}, false, true
}
