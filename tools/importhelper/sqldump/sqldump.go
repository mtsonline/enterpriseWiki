// Package sqldump reads rows out of a dump of a database written as SQL
// text. It is a reader, not a database: nothing of the dump is executed,
// no connection is opened, and a statement it does not know is skipped.
//
// It reads the forms the usual tools write:
//
//   - PostgreSQL (pg_dump, plain format): blocks "COPY table (columns)
//     FROM stdin;" with one line per row, and INSERT statements;
//   - MySQL and MariaDB (mysqldump): INSERT statements with many rows,
//     names in backticks, backslash escapes in texts;
//   - SQL Server (scripts with data): "INSERT [dbo].[table] (…) VALUES (…)"
//     with N'…' texts and batches ended by GO;
//   - Oracle (export as INSERT statements): "Insert into TABLE (…) values
//     (…);" with to_date(…), to_clob(…) and texts joined by ||.
//
// A dump of a whole system holds far more than a reader may want
// (password hashes, keys, the content of every area). So the caller names
// the tables and columns it reads; every other value is passed over
// without being kept in memory.
package sqldump

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits of one dump. They guard against input that is broken or hostile;
// a real dump stays far below them.
const (
	DefaultMaxValueBytes = 64 << 20
	maxColumns           = 4000
	maxTables            = 200000
	maxNameBytes         = 512
)

// Table is what the dump holds of one table: never a value.
type Table struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns,omitempty"`
	Rows    int64    `json:"rows"`
	// Read says that the caller asked for rows of the table.
	Read bool `json:"read"`
	// Unreadable counts rows that could not be given to the caller: no
	// column names known, a value over the limit, a statement that broke off.
	Unreadable int64 `json:"unreadable,omitempty"`
}

// Options say what to read.
type Options struct {
	// Wanted is asked once per table (name without schema, upper case). ok
	// false skips the table: its values are not kept. column is asked per
	// column (upper case) and may be nil for all columns.
	Wanted func(table string) (column func(string) bool, ok bool)
	// Row gets every row of a wanted table with its wanted columns. A value
	// that is not set is "". The map is reused.
	Row func(table string, rec map[string]string) error
	// MaxValueBytes is the largest value kept; a row with a larger one is
	// counted as unreadable. 0 means DefaultMaxValueBytes.
	MaxValueBytes int
}

// Read reads the dump and returns its tables in the order of their first
// appearance. A statement that cannot be read is skipped and counted; only
// an error of the reader itself or of Row ends the reading.
func Read(r io.Reader, o Options) ([]Table, error) {
	p := &parser{lex: lexer{r: bufio.NewReaderSize(r, 1<<16), max: o.MaxValueBytes}, o: o, tables: map[string]*tableState{}}
	if p.lex.max <= 0 {
		p.lex.max = DefaultMaxValueBytes
	}
	if err := p.run(); err != nil {
		return nil, err
	}
	out := make([]Table, 0, len(p.order))
	for _, name := range p.order {
		out = append(out, p.tables[name].Table)
	}
	return out, nil
}

// tableState is a table while reading.
type tableState struct {
	Table
	bools  map[string]bool   // columns the definition calls boolean
	asked  bool              // Wanted was asked
	column func(string) bool // its answer
}

type parser struct {
	lex    lexer
	o      Options
	tables map[string]*tableState
	order  []string
	rec    map[string]string
}

// errBroken marks a statement that could not be read; the parser goes on
// behind it.
var errBroken = errors.New("sqldump: statement not understood")

// errTooLarge marks a value over the limit.
var errTooLarge = errors.New("sqldump: value over the limit")

func (p *parser) table(name string) (*tableState, error) {
	if t := p.tables[name]; t != nil {
		return t, nil
	}
	if len(p.tables) >= maxTables {
		return nil, fmt.Errorf("sqldump: more than %d tables", maxTables)
	}
	t := &tableState{Table: Table{Name: name}}
	p.tables[name] = t
	p.order = append(p.order, name)
	return t, nil
}

// wanted asks the caller once whether the table is read.
func (p *parser) wanted(t *tableState) bool {
	if !t.asked {
		t.asked = true
		if p.o.Wanted != nil && p.o.Row != nil {
			t.column, t.Read = p.o.Wanted(t.Name)
		}
	}
	return t.Read
}

func (p *parser) run() error {
	for {
		word, err := p.lex.statementWord()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch word {
		case "INSERT":
			err = p.insert()
		case "COPY":
			err = p.copy()
		case "CREATE":
			err = p.create()
		case "GO", "REM", "PROMPT", "SET", "USE", "PRINT", "DELIMITER":
			// commands of one line (a SET with ";" ends there as well)
			err = p.lex.skipLine()
		default:
			err = p.lex.skipStatement()
		}
		if errors.Is(err, errBroken) || errors.Is(err, errTooLarge) {
			err = p.lex.skipStatement()
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// create reads the names of the columns of "CREATE TABLE name (…)" and
// which of them are boolean; every other CREATE is skipped.
func (p *parser) create() error {
	l := &p.lex
	tok, err := l.next(false)
	if err != nil {
		return err
	}
	for tok.kind == tWord && (tok.upper == "GLOBAL" || tok.upper == "TEMPORARY" || tok.upper == "UNLOGGED" || tok.upper == "TEMP") {
		if tok, err = l.next(false); err != nil {
			return err
		}
	}
	if tok.kind != tWord || tok.upper != "TABLE" {
		return l.skipStatement()
	}
	name, tok, err := p.name()
	if err != nil {
		return err
	}
	for name == "IF" || name == "NOT" || name == "EXISTS" {
		// IF NOT EXISTS: three words read as names
		l.unread(tok)
		if name, tok, err = p.name(); err != nil {
			return err
		}
	}
	if tok.kind != tPunct || tok.text != "(" {
		return l.skipStatement()
	}
	t, err := p.table(name)
	if err != nil {
		return err
	}
	var columns []string
	bools := map[string]bool{}
	for {
		// one item: a column (name and type) or a constraint
		first, err := l.next(true)
		if err != nil {
			return err
		}
		item := ""
		if first.kind == tWord || first.kind == tName {
			item = strings.ToUpper(first.text)
		}
		typ, depth, isName := "", 0, first.kind == tName
		for {
			tok, err := l.next(true)
			if err != nil {
				return err
			}
			if tok.kind == tPunct && tok.text == "(" {
				depth++
				if depth == 1 && len(typ) < 40 {
					typ += "("
				}
				continue
			}
			if tok.kind == tPunct && tok.text == ")" {
				if depth == 0 {
					p.column(&columns, bools, item, typ, isName)
					t.Columns, t.bools = columns, bools
					return l.skipStatement()
				}
				depth--
				if depth == 0 && len(typ) < 40 {
					typ += ")"
				}
				continue
			}
			if tok.kind == tPunct && tok.text == "," && depth == 0 {
				p.column(&columns, bools, item, typ, isName)
				break
			}
			if len(typ) < 40 && (depth == 0 && strings.Count(typ, " ") == 0 || depth == 1) {
				if depth == 0 && typ != "" {
					typ += " "
				}
				typ += strings.ToUpper(tok.text)
			}
		}
		if len(columns) > maxColumns {
			return errBroken
		}
	}
}

// constraints start an item of CREATE TABLE that is no column.
var constraints = map[string]bool{"PRIMARY": true, "KEY": true, "UNIQUE": true, "CONSTRAINT": true, "INDEX": true,
	"FOREIGN": true, "CHECK": true, "FULLTEXT": true, "SPATIAL": true, "PERIOD": true, "LIKE": true, "EXCLUDE": true}

func (p *parser) column(columns *[]string, bools map[string]bool, name, typ string, quoted bool) {
	if name == "" || !quoted && constraints[name] {
		return
	}
	*columns = append(*columns, name)
	// the first word of the type, with its length: BOOLEAN, BIT, TINYINT(1)
	if f := strings.Fields(typ); len(f) > 0 && (strings.HasPrefix(f[0], "BOOL") || f[0] == "BIT" || f[0] == "BIT(1)" || f[0] == "TINYINT(1)") {
		bools[name] = true
	}
}

// name reads the name of a table ("schema"."table", `table`, [dbo].[table],
// SCHEMA.TABLE) and returns its last part in upper case and the token
// behind it.
func (p *parser) name() (string, token, error) {
	l := &p.lex
	name := ""
	for {
		tok, err := l.next(true)
		if err != nil {
			return "", tok, err
		}
		if tok.kind != tWord && tok.kind != tName {
			return "", tok, errBroken
		}
		if tok.kind == tName && tok.quote == '`' {
			l.backslash = true // names in backticks: a dump of MySQL or MariaDB
		}
		name = strings.ToUpper(tok.text)
		if tok, err = l.next(true); err != nil {
			return "", tok, err
		}
		if tok.kind != tPunct || tok.text != "." {
			if len(name) > maxNameBytes {
				return "", tok, errBroken
			}
			return name, tok, nil
		}
	}
}

// columnList reads "(a, b, c)" behind its "(".
func (p *parser) columnList() ([]string, error) {
	var columns []string
	for {
		tok, err := p.lex.next(true)
		if err != nil {
			return nil, err
		}
		if tok.kind != tWord && tok.kind != tName {
			return nil, errBroken
		}
		columns = append(columns, strings.ToUpper(tok.text))
		if len(columns) > maxColumns {
			return nil, errBroken
		}
		if tok, err = p.lex.next(true); err != nil {
			return nil, err
		}
		if tok.kind == tPunct && tok.text == ")" {
			return columns, nil
		}
		if tok.kind != tPunct || tok.text != "," {
			return nil, errBroken
		}
	}
}

// insert reads "INSERT [INTO] name [(columns)] VALUES (…)[, (…)]…".
func (p *parser) insert() error {
	l := &p.lex
	tok, err := l.next(false)
	if err != nil {
		return err
	}
	for tok.kind == tWord && (tok.upper == "INTO" || tok.upper == "IGNORE" || tok.upper == "LOW_PRIORITY" || tok.upper == "DELAYED" || tok.upper == "HIGH_PRIORITY") {
		if tok, err = l.next(false); err != nil {
			return err
		}
	}
	l.unread(tok)
	name, tok, err := p.name()
	if err != nil {
		return err
	}
	t, err := p.table(name)
	if err != nil {
		return err
	}
	columns := t.Columns
	if tok.kind == tPunct && tok.text == "(" {
		if columns, err = p.columnList(); err != nil {
			return err
		}
		if t.Columns == nil {
			t.Columns = columns
		}
		if tok, err = l.next(false); err != nil {
			return err
		}
	}
	for tok.kind == tWord && tok.upper != "VALUES" {
		// OVERRIDING SYSTEM VALUE; anything else (SELECT, SET, DEFAULT) is no data
		if tok.upper != "OVERRIDING" && tok.upper != "SYSTEM" && tok.upper != "USER" && tok.upper != "VALUE" {
			return errBroken
		}
		if tok, err = l.next(false); err != nil {
			return err
		}
	}
	if tok.kind != tWord {
		return errBroken
	}
	read := p.wanted(t)
	for {
		if tok, err = l.next(false); err != nil {
			return err
		}
		if tok.kind != tPunct || tok.text != "(" {
			return errBroken
		}
		if err := p.tuple(t, columns, read); err != nil {
			if errors.Is(err, errBroken) || errors.Is(err, errTooLarge) {
				t.Rows++
				t.Unreadable++
			}
			return err
		}
		tok, err = l.next(false)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if tok.kind == tPunct && tok.text == "," {
			continue
		}
		if tok.kind == tPunct && tok.text == ";" {
			return nil
		}
		if tok.kind == tWord && tok.upper == "ON" {
			return l.skipStatement() // ON CONFLICT …, ON DUPLICATE KEY …
		}
		// no ";" (scripts of SQL Server): the next statement begins here
		l.unread(tok)
		return nil
	}
}

// tuple reads the values of one row behind its "(" and gives the row to
// the caller.
func (p *parser) tuple(t *tableState, columns []string, read bool) error {
	l := &p.lex
	if p.rec == nil {
		p.rec = map[string]string{}
	}
	clear(p.rec)
	usable := read && len(columns) > 0
	for i := 0; ; i++ {
		col := ""
		if i < len(columns) {
			col = columns[i]
		}
		keep := usable && col != "" && (t.column == nil || t.column(col))
		v, null, err := l.expr(keep)
		if err != nil {
			return err
		}
		if keep && !null {
			if t.bools[col] {
				v = boolean(v)
			}
			p.rec[col] = v
		}
		tok, err := l.next(false)
		if err != nil {
			return err
		}
		if tok.kind == tPunct && tok.text == ")" {
			if usable && i+1 != len(columns) {
				usable = false // more or fewer values than columns
			}
			break
		}
		if tok.kind != tPunct || tok.text != "," {
			return errBroken
		}
	}
	t.Rows++
	if !read {
		return nil
	}
	if !usable {
		t.Unreadable++
		return nil
	}
	return p.o.Row(t.Name, p.rec)
}

// boolean writes the forms of a boolean as "true" and "false".
func boolean(v string) string {
	switch strings.ToLower(v) {
	case "t", "1", "true", "y", "\x01":
		return "true"
	case "f", "0", "false", "n", "\x00":
		return "false"
	}
	return v
}

// copy reads "COPY name (columns) FROM stdin;" of PostgreSQL and the lines
// of data behind it, up to the line "\.".
func (p *parser) copy() error {
	l := &p.lex
	name, tok, err := p.name()
	if err != nil {
		return err
	}
	t, err := p.table(name)
	if err != nil {
		return err
	}
	columns := t.Columns
	if tok.kind == tPunct && tok.text == "(" {
		if columns, err = p.columnList(); err != nil {
			return err
		}
		if t.Columns == nil {
			t.Columns = columns
		}
		if tok, err = l.next(false); err != nil {
			return err
		}
	}
	if tok.kind != tWord || tok.upper != "FROM" {
		return errBroken // COPY … TO, or a form without data in the dump
	}
	if tok, err = l.next(false); err != nil {
		return err
	}
	if tok.kind != tWord || tok.upper != "STDIN" {
		return errBroken
	}
	if err := l.skipStatement(); err != nil {
		return err
	}
	if err := l.skipLine(); err != nil {
		return err
	}
	read := p.wanted(t)
	if p.rec == nil {
		p.rec = map[string]string{}
	}
	keep := make([]bool, len(columns))
	for i, c := range columns {
		keep[i] = read && (t.column == nil || t.column(c))
	}
	for {
		fields, end, err := l.copyLine(keep)
		if errors.Is(err, errTooLarge) {
			t.Rows++
			t.Unreadable++
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if end {
			return nil
		}
		t.Rows++
		if !read {
			continue
		}
		if len(fields) != len(columns) || len(columns) == 0 {
			t.Unreadable++
			continue
		}
		clear(p.rec)
		for i, f := range fields {
			if keep[i] && !f.null {
				v := f.text
				if t.bools[columns[i]] {
					v = boolean(v)
				}
				p.rec[columns[i]] = v
			}
		}
		if err := p.o.Row(t.Name, p.rec); err != nil {
			return err
		}
	}
}

// ---------------------------------------------------------------- lexer

type tokenKind int

const (
	tWord   tokenKind = iota // a bare word or number
	tName                    // a quoted name: "x", `x`, [x]
	tString                  // a text: '…'
	tPunct                   // one character of punctuation; "||" and "::" as one
)

type token struct {
	kind  tokenKind
	text  string
	upper string // of a word
	quote byte   // of a name
}

// lexer reads the dump byte by byte. backslash says that a backslash in a
// text escapes the next character (MySQL and MariaDB); it is set by the
// first name in backticks and by the header of such a dump.
type lexer struct {
	r         *bufio.Reader
	max       int
	backslash bool
	pending   *token
	sniffed   bool
}

func (l *lexer) unread(t token) { l.pending = &t }

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c == '#' || c == '@' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// skipSpace skips spaces and comments.
func (l *lexer) skipSpace() error {
	for {
		n, err := l.r.Peek(2)
		if len(n) == 0 {
			return err
		}
		c := n[0]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == 0xEF || c == 0xBB || c == 0xBF:
			_, _ = l.r.ReadByte()
		case c == '-' && len(n) == 2 && n[1] == '-':
			if err := l.comment(); err != nil {
				return err
			}
		case c == '/' && len(n) == 2 && n[1] == '*':
			_, _ = l.r.Discard(2)
			prev := byte(0)
			for {
				c, err := l.r.ReadByte()
				if err != nil {
					return err
				}
				if prev == '*' && c == '/' {
					break
				}
				prev = c
			}
		default:
			return nil
		}
	}
}

// comment reads a comment of one line. The header of a dump of MySQL or
// MariaDB says which escapes its texts use.
func (l *lexer) comment() error {
	line, err := l.line(200)
	if !l.sniffed && (strings.Contains(line, "MySQL dump") || strings.Contains(line, "MariaDB dump")) {
		l.backslash = true
	}
	if strings.Contains(line, "dump") {
		l.sniffed = true
	}
	return err
}

// line reads to the end of the line and returns at most max bytes of it.
func (l *lexer) line(max int) (string, error) {
	var b []byte
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return string(b), err
		}
		if c == '\n' {
			return string(b), nil
		}
		if len(b) < max {
			b = append(b, c)
		}
	}
}

func (l *lexer) skipLine() error {
	l.pending = nil
	_, err := l.line(0)
	return err
}

// statementWord skips to the next statement and returns its first word in
// upper case.
func (l *lexer) statementWord() (string, error) {
	for {
		tok, err := l.next(false)
		if err != nil {
			return "", err
		}
		// a comment of MySQL (#) and a command of the client of
		// PostgreSQL (\connect) are one line
		if tok.kind == tWord && strings.HasPrefix(tok.text, "#") || tok.kind == tPunct && tok.text == `\` {
			if err := l.skipLine(); err != nil {
				return "", err
			}
			continue
		}
		if tok.kind == tWord {
			return tok.upper, nil
		}
	}
}

// skipStatement skips to the end of the statement: its ";", or a line
// that holds only GO (the end of a batch in scripts of SQL Server).
func (l *lexer) skipStatement() error {
	depth := 0
	for {
		tok, err := l.next(false)
		if err != nil {
			return err
		}
		switch {
		case tok.kind == tPunct && tok.text == "(":
			depth++
		case tok.kind == tPunct && tok.text == ")":
			depth--
		case tok.kind == tPunct && tok.text == ";" && depth <= 0:
			return nil
		case tok.kind == tWord && tok.upper == "GO" && depth <= 0:
			return l.skipLine()
		}
	}
}

// next returns the next token. keep says whether the text of a string is
// wanted; without it a text is passed over and not kept.
func (l *lexer) next(keep bool) (token, error) {
	if l.pending != nil {
		t := *l.pending
		l.pending = nil
		return t, nil
	}
	if err := l.skipSpace(); err != nil {
		return token{}, err
	}
	c, err := l.r.ReadByte()
	if err != nil {
		return token{}, err
	}
	switch {
	case c == '\'':
		s, err := l.quoted('\'', l.backslash, keep)
		return token{kind: tString, text: s}, err
	case c == '"' || c == '`':
		s, err := l.quoted(c, false, true)
		return token{kind: tName, text: s, quote: c}, err
	case c == '[':
		s, err := l.quoted(']', false, true)
		return token{kind: tName, text: s, quote: c}, err
	case c == '$':
		if s, ok, err := l.dollar(keep); ok || err != nil {
			return token{kind: tString, text: s}, err
		}
	case c == '|' || c == ':':
		if n, _ := l.r.Peek(1); len(n) == 1 && n[0] == c {
			_, _ = l.r.ReadByte()
			return token{kind: tPunct, text: string([]byte{c, c})}, nil
		}
		return token{kind: tPunct, text: string(c)}, nil
	}
	if !isWordByte(c) && c != '.' || c == '.' {
		if c == '.' {
			if n, _ := l.r.Peek(1); len(n) == 0 || n[0] < '0' || n[0] > '9' {
				return token{kind: tPunct, text: "."}, nil
			}
		} else {
			return token{kind: tPunct, text: string(c)}, nil
		}
	}
	word := []byte{c}
	for {
		n, err := l.r.Peek(1)
		if err != nil || len(n) == 0 {
			break
		}
		// a number goes on behind its point and its exponent
		num := word[0] >= '0' && word[0] <= '9' || word[0] == '.'
		if !isWordByte(n[0]) && !(num && (n[0] == '.' || (n[0] == '+' || n[0] == '-') && (word[len(word)-1] == 'e' || word[len(word)-1] == 'E'))) {
			break
		}
		_, _ = l.r.ReadByte()
		if len(word) < maxNameBytes {
			word = append(word, n[0])
		}
	}
	t := token{kind: tWord, text: string(word), upper: strings.ToUpper(string(word))}
	// a text with a prefix: N'…', E'…', B'…', X'…', q'[…]', _utf8mb4'…'
	if n, _ := l.r.Peek(1); len(n) == 1 && n[0] == '\'' {
		switch {
		case t.upper == "N" || t.upper == "B" || t.upper == "U&" || strings.HasPrefix(t.upper, "_"):
			_, _ = l.r.ReadByte()
			s, err := l.quoted('\'', l.backslash, keep)
			return token{kind: tString, text: s}, err
		case t.upper == "E":
			_, _ = l.r.ReadByte()
			s, err := l.quoted('\'', true, keep)
			return token{kind: tString, text: s}, err
		case t.upper == "X":
			_, _ = l.r.ReadByte()
			s, err := l.quoted('\'', false, keep)
			return token{kind: tString, text: unhex(s)}, err
		case t.upper == "Q" || t.upper == "NQ":
			_, _ = l.r.ReadByte()
			s, err := l.oracleQuoted(keep)
			return token{kind: tString, text: s}, err
		}
	}
	return t, nil
}

// quoted reads to the closing quote; a doubled quote is the quote itself.
func (l *lexer) quoted(end byte, backslash, keep bool) (string, error) {
	var b []byte
	over := false
	add := func(c byte) {
		if !keep {
			return
		}
		if len(b) >= l.max {
			over = true
			return
		}
		b = append(b, c)
	}
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return "", err
		}
		switch {
		case c == end:
			if n, _ := l.r.Peek(1); len(n) == 1 && n[0] == end {
				_, _ = l.r.ReadByte()
				add(c)
				continue
			}
			if over {
				return "", errTooLarge
			}
			return string(b), nil
		case c == '\\' && backslash:
			e, err := l.r.ReadByte()
			if err != nil {
				return "", err
			}
			switch e {
			case 'n':
				add('\n')
			case 'r':
				add('\r')
			case 't':
				add('\t')
			case '0':
				add(0)
			case 'b':
				add('\b')
			case 'Z':
				add(0x1a)
			default:
				add(e) // \\, \', \" and every other character stand for themselves
			}
		default:
			add(c)
		}
	}
}

// dollar reads a text in dollar quotes of PostgreSQL ($$…$$, $tag$…$tag$)
// behind its first "$". ok is false when it is no such text.
func (l *lexer) dollar(keep bool) (string, bool, error) {
	peek, _ := l.r.Peek(64)
	end := -1
	for i, c := range peek {
		if c == '$' {
			end = i
			break
		}
		if !isWordByte(c) || c == '$' {
			break
		}
	}
	if end < 0 {
		return "", false, nil
	}
	tag := "$" + string(peek[:end]) + "$"
	if _, err := l.r.Discard(end + 1); err != nil {
		return "", true, err
	}
	// tail holds the last bytes read, to find the closing tag
	var b []byte
	tail := make([]byte, 0, len(tag))
	over := false
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return "", true, err
		}
		if len(tail) == len(tag) {
			copy(tail, tail[1:])
			tail = tail[:len(tag)-1]
		}
		tail = append(tail, c)
		if keep {
			if len(b) >= l.max+len(tag) {
				over = true
			} else {
				b = append(b, c)
			}
		}
		if string(tail) == tag {
			if over {
				return "", true, errTooLarge
			}
			if !keep {
				return "", true, nil
			}
			return string(b[:len(b)-len(tag)]), true, nil
		}
	}
}

// oracleQuoted reads q'[…]' behind "q'": the character after the quote
// opens the text, its partner and a quote close it.
func (l *lexer) oracleQuoted(keep bool) (string, error) {
	open, err := l.r.ReadByte()
	if err != nil {
		return "", err
	}
	closing := open
	switch open {
	case '[':
		closing = ']'
	case '(':
		closing = ')'
	case '{':
		closing = '}'
	case '<':
		closing = '>'
	}
	var b []byte
	over := false
	prev := byte(0)
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return "", err
		}
		if c == '\'' && prev == closing {
			if over {
				return "", errTooLarge
			}
			if keep && len(b) > 0 {
				b = b[:len(b)-1]
			}
			return string(b), nil
		}
		if keep {
			if len(b) >= l.max {
				over = true
			} else {
				b = append(b, c)
			}
		}
		prev = c
	}
}

// unhex is the text behind hexadecimal digits, "" when it is no text.
func unhex(s string) string {
	b, err := hex.DecodeString(s)
	if err != nil || !utf8.Valid(b) {
		return ""
	}
	return string(b)
}

// textFunctions return their first argument as it is.
var textFunctions = map[string]bool{"CAST": true, "TO_DATE": true, "TO_TIMESTAMP": true, "TO_TIMESTAMP_TZ": true, "TO_CLOB": true,
	"TO_NCLOB": true, "TO_CHAR": true, "TO_NCHAR": true, "TO_NUMBER": true, "UNISTR": true, "TRIM": true}

// expr reads one value: texts, numbers and NULL, joined by || or +, with
// the wrappers the tools write around them (CAST(… AS …), to_date(…, …),
// CONVERT(type, …), CHR(10), 'x'::type). null says that the value is not
// set. Without keep the value is passed over.
func (l *lexer) expr(keep bool) (string, bool, error) {
	var out strings.Builder
	null := true
	for {
		v, isNull, err := l.term(keep)
		if err != nil {
			return "", false, err
		}
		if !isNull {
			null = false
			if keep {
				if out.Len()+len(v) > l.max {
					return "", false, errTooLarge
				}
				out.WriteString(v)
			}
		}
		// what may follow a term
		for {
			tok, err := l.next(false)
			if err != nil {
				return "", false, err
			}
			if tok.kind == tPunct && tok.text == "::" {
				if err := l.typeName(); err != nil { // 'x'::character varying(10)
					return "", false, err
				}
				continue
			}
			if tok.kind == tWord && tok.upper == "COLLATE" {
				if _, err := l.next(false); err != nil {
					return "", false, err
				}
				continue
			}
			if tok.kind == tPunct && (tok.text == "||" || tok.text == "+") {
				break
			}
			l.unread(tok)
			return out.String(), null, nil
		}
	}
}

// typeName passes over the name of a type behind "::".
func (l *lexer) typeName() error {
	for {
		tok, err := l.next(false)
		if err != nil {
			return err
		}
		if tok.kind == tPunct && tok.text == "(" {
			if err := l.closing(); err != nil {
				return err
			}
			continue
		}
		if tok.kind == tPunct && tok.text == "[" || tok.kind == tName && tok.quote == '[' {
			continue // an array type: text[]
		}
		if tok.kind != tWord && tok.kind != tName {
			l.unread(tok)
			return nil
		}
	}
}

// closing passes over everything up to the ")" that closes an open "(".
func (l *lexer) closing() error {
	depth := 1
	for depth > 0 {
		tok, err := l.next(false)
		if err != nil {
			return err
		}
		if tok.kind == tPunct && tok.text == "(" {
			depth++
		}
		if tok.kind == tPunct && tok.text == ")" {
			depth--
		}
		if tok.kind == tPunct && tok.text == ";" {
			return errBroken
		}
	}
	return nil
}

func (l *lexer) term(keep bool) (string, bool, error) {
	tok, err := l.next(keep)
	if err != nil {
		return "", false, err
	}
	switch tok.kind {
	case tString:
		return tok.text, false, nil
	case tName:
		return tok.text, false, nil // "text" in a dialect that quotes texts so
	case tPunct:
		switch tok.text {
		case "(":
			v, null, err := l.expr(keep)
			if err != nil {
				return "", false, err
			}
			if err := l.closing(); err != nil {
				return "", false, err
			}
			return v, null, nil
		case "-", "+":
			v, null, err := l.term(keep)
			if tok.text == "-" && !null {
				v = "-" + v
			}
			return v, null, err
		}
		return "", false, errBroken
	}
	switch tok.upper {
	case "NULL", "DEFAULT":
		return "", true, nil
	}
	if strings.HasPrefix(tok.upper, "_") {
		// a text with its character set before it: _binary 'x', _utf8mb4 'x'
		if next, err := l.next(keep); err == nil && next.kind == tString {
			return next.text, false, nil
		} else if err == nil {
			l.unread(next)
		}
	}
	after, err := l.next(false)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	if err != nil || after.kind != tPunct || after.text != "(" {
		if err == nil {
			l.unread(after)
		}
		if strings.HasPrefix(tok.upper, "0X") && len(tok.text) > 2 {
			return unhex(tok.text[2:]), false, nil
		}
		return tok.text, false, nil
	}
	// a function
	switch {
	case textFunctions[tok.upper]:
		v, null, err := l.expr(keep)
		if err != nil {
			return "", false, err
		}
		return v, null, l.closing()
	case tok.upper == "CONVERT":
		// CONVERT(type, value[, style]) of SQL Server: the value is the
		// second argument; CONVERT(value USING charset) of MySQL: the first
		first, null, err := l.expr(keep)
		if err != nil {
			return "", false, err
		}
		tok, err := l.next(false)
		if err != nil {
			return "", false, err
		}
		if tok.kind == tPunct && tok.text == "(" { // a type with a length
			if err := l.closing(); err != nil {
				return "", false, err
			}
			if tok, err = l.next(false); err != nil {
				return "", false, err
			}
		}
		if tok.kind == tPunct && tok.text == "," {
			v, null, err := l.expr(keep)
			if err != nil {
				return "", false, err
			}
			return v, null, l.closing()
		}
		l.unread(tok)
		return first, null, l.closing()
	case tok.upper == "CHR" || tok.upper == "CHAR" || tok.upper == "NCHAR" || tok.upper == "NCHR":
		v, _, err := l.expr(true)
		if err != nil {
			return "", false, err
		}
		n, convErr := strconv.Atoi(strings.TrimSpace(v))
		if err := l.closing(); err != nil {
			return "", false, err
		}
		if convErr != nil || n < 0 || n > utf8.MaxRune {
			return "", false, nil
		}
		return string(rune(n)), false, nil
	case tok.upper == "EMPTY_CLOB" || tok.upper == "EMPTY_BLOB":
		return "", false, l.closing()
	case tok.upper == "HEXTORAW":
		v, null, err := l.expr(keep)
		if err != nil {
			return "", false, err
		}
		return unhex(v), null, l.closing()
	}
	// a function this reader does not know: its value is not guessed
	return "", true, l.closing()
}

// copyField is one value of a line of COPY data.
type copyField struct {
	text string
	null bool
}

// copyLine reads one line of COPY data: values parted by tabs, \N for a
// value that is not set, backslash escapes. end is the line "\.". Values
// of columns that are not kept are passed over.
func (l *lexer) copyLine(keep []bool) (fields []copyField, end bool, err error) {
	var b []byte
	i, first, over, sawNull := 0, true, false, false
	wanted := func() bool { return i < len(keep) && keep[i] }
	add := func(c byte) {
		if !wanted() {
			return
		}
		if len(b) >= l.max {
			over = true
			return
		}
		b = append(b, c)
	}
	finish := func() {
		fields = append(fields, copyField{text: string(b), null: sawNull})
		b, sawNull = b[:0], false
		i++
	}
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return nil, false, err
		}
		switch {
		case c == '\n':
			if len(fields) == 0 && first {
				return nil, false, nil // an empty line: a row with one empty value
			}
			finish()
			if over {
				return nil, false, errTooLarge
			}
			return fields, false, nil
		case c == '\r':
		case c == '\t':
			finish()
		case c == '\\':
			e, err := l.r.ReadByte()
			if err != nil {
				return nil, false, err
			}
			switch e {
			case '.':
				if first && len(fields) == 0 {
					_, err := l.line(0)
					if errors.Is(err, io.EOF) {
						err = nil
					}
					return nil, true, err
				}
				add('.')
			case 'N':
				sawNull = true
			case 'n':
				add('\n')
			case 'r':
				add('\r')
			case 't':
				add('\t')
			case 'b':
				add('\b')
			case 'f':
				add('\f')
			case 'v':
				add('\v')
			default:
				add(e)
			}
		default:
			add(c)
		}
		first = false
	}
}
