package main

import "strings"

// The keywords and punctuation that the parser reads.
const (
	kwAbstract  lexeme = "abstract"
	kwBy        lexeme = "by"
	kwConst     lexeme = "const"
	kwEnsures   lexeme = "ensures"
	kwImport    lexeme = "import"
	kwInclude   lexeme = "include"
	kwLemma     lexeme = "lemma"
	kwMethod    lexeme = "method"
	kwModule    lexeme = "module"
	kwOpened    lexeme = "opened"
	kwRefines   lexeme = "refines"
	kwRequires  lexeme = "requires"
	kwReturns   lexeme = "returns"
	kwType      lexeme = "type"
	tokAssign   lexeme = ":="
	tokColon    lexeme = ":"
	tokDot      lexeme = "."
	tokEquals   lexeme = "="
	tokOpen     lexeme = "{"
	tokClose    lexeme = "}"
	tokParen    lexeme = "("
	tokParenEnd lexeme = ")"
	tokBracket  lexeme = "["
	tokBrackEnd lexeme = "]"
	tokAngle    lexeme = "<"
	tokAngleEnd lexeme = ">"
)

// separator joins the names of a module path and of a qualified declaration.
const separator = string(tokDot)

// callableKinds are the declarations that have a signature, clauses and an optional body.
func callableKinds() map[lexeme]bool {
	return map[lexeme]bool{kwMethod: true, kwLemma: true, "function": true, "predicate": true, "constructor": true}
}

// declStarts are the words that end the previous declaration at module level.
func declStarts() map[lexeme]bool {
	return map[lexeme]bool{
		kwInclude: true, kwModule: true, kwImport: true, kwMethod: true, kwLemma: true, "function": true,
		"predicate": true, "constructor": true, kwConst: true, kwType: true, "datatype": true,
		"codatatype": true, "newtype": true, "class": true, "trait": true, "iterator": true, "ghost": true,
		"static": true, "opaque": true, "twostate": true, "least": true, "greatest": true, kwAbstract: true,
		"var": true,
	}
}

// clauseWords start a specification clause.
func clauseWords() map[lexeme]bool {
	return map[lexeme]bool{kwRequires: true, kwEnsures: true, "modifies": true, "decreases": true, "reads": true}
}

// continuingWords are words after which a brace opens a set or multiset display, not a body.
func continuingWords() map[lexeme]bool {
	return map[lexeme]bool{"in": true, "then": true, "else": true, "multiset": true, "iset": true}
}

// position is a 1-based source position.
type position struct {
	line int
	col  int
}

func (p position) atOrBefore(q position) bool {
	return p.line < q.line || (p.line == q.line && p.col <= q.col)
}

// include is one include directive.
type include struct {
	path string
	line int
}

// importRef is one import of a module, by the module that it names.
type importRef struct {
	target string
	line   int
}

// decl is one declaration of a module.
type decl struct {
	kind      lexeme
	name      string
	line      int
	params    bool
	hasBody   bool
	requires  [][]token
	ensures   [][]token
	container *module
}

// module is one Dafny module. Its path names its outer modules, separated by dots.
type module struct {
	name     string
	path     string
	abstract bool
	refines  string
	file     string
	start    position
	end      position
	parent   *module
	decls    []*decl
	imports  []importRef
}

// within reports whether m is outer or the same as m.
func (m *module) within(outer *module) bool {
	for cur := m; cur != nil; cur = cur.parent {
		if cur == outer {
			return true
		}
	}
	return false
}

// sourceFile is one parsed Dafny file.
type sourceFile struct {
	name     string
	src      string
	tokens   []token
	includes []include
	modules  []*module
}

// moduleAt returns the innermost module that contains the position, or nil.
func (f *sourceFile) moduleAt(p position) *module {
	var best *module
	for _, m := range f.modules {
		if m.start.atOrBefore(p) && p.atOrBefore(m.end) && (best == nil || best.start.atOrBefore(m.start)) {
			best = m
		}
	}
	return best
}

// parser builds the modules and declarations of one file from its tokens.
type parser struct {
	file *sourceFile
	toks []token
	i    int
}

func parseFile(name, src string) *sourceFile {
	f := &sourceFile{name: name, src: src, tokens: tokenize(src)}
	p := &parser{file: f, toks: f.tokens}
	p.items(nil)
	return f
}

func (p *parser) at(offset int) lexeme {
	if p.i+offset < len(p.toks) {
		return p.toks[p.i+offset].text
	}
	return ""
}

func (p *parser) done() bool { return p.i >= len(p.toks) }

// items parses declarations until the end of the file or the brace that closes parent.
func (p *parser) items(parent *module) {
	abstract := false
	for !p.done() {
		switch word := p.at(0); {
		case word == tokClose && parent != nil:
			return
		case word == attributeOpen:
			p.skipBalanced()
		case word == kwAbstract:
			abstract = true
			p.i++
		case word == kwInclude && p.i+1 < len(p.toks) && p.toks[p.i+1].kind == kindString:
			p.file.includes = append(p.file.includes, include{path: unquote(string(p.at(1))), line: p.toks[p.i].line})
			p.i += 2
		case word == kwModule:
			p.module(parent, abstract)
			abstract = false
		case word == kwImport:
			p.importDecl(parent)
		case callableKinds()[word]:
			p.callable(parent)
		case word == kwConst || word == kwType:
			p.valued(parent)
		case word == tokOpen:
			p.skipBalanced()
		default:
			p.i++
		}
	}
}

func (p *parser) module(parent *module, abstract bool) {
	start := p.toks[p.i]
	p.i++
	p.skipAttributes()
	m := &module{
		name: p.dotted(), abstract: abstract, file: p.file.name, parent: parent,
		start: position{start.line, start.col},
	}
	m.path = m.name
	if parent != nil {
		m.path = parent.path + separator + m.name
	}
	if p.at(0) == kwRefines {
		p.i++
		m.refines = p.dotted()
	}
	p.file.modules = append(p.file.modules, m)
	if p.at(0) != tokOpen {
		return
	}
	p.i++
	p.items(m)
	if !p.done() {
		m.end = position{p.toks[p.i].line, p.toks[p.i].col}
		p.i++
	}
}

// dotted reads a name such as A or A.B.
func (p *parser) dotted() string {
	var parts []string
	for !p.done() && p.toks[p.i].kind == kindIdent {
		parts = append(parts, string(p.at(0)))
		p.i++
		if p.at(0) != tokDot {
			break
		}
		p.i++
	}
	return strings.Join(parts, separator)
}

func (p *parser) importDecl(parent *module) {
	line := p.toks[p.i].line
	p.i++
	if p.at(0) == kwOpened {
		p.i++
	}
	target := p.dotted()
	if p.at(0) == tokEquals || p.at(0) == tokColon {
		p.i++
		target = p.dotted()
	}
	if parent != nil {
		parent.imports = append(parent.imports, importRef{target: target, line: line})
	}
}

// callable parses a method, lemma, function, predicate or constructor.
func (p *parser) callable(parent *module) {
	d := &decl{kind: p.at(0), container: parent}
	p.i++
	p.skipAttributes()
	if !p.done() && p.toks[p.i].kind == kindIdent {
		d.name, d.line = string(p.at(0)), p.toks[p.i].line
		p.i++
	}
	if p.at(0) == tokAngle {
		p.skipAngles()
	}
	if p.at(0) == tokParen {
		d.params = p.at(1) != tokParenEnd
		p.skipBalanced()
	}
	p.signature()
	p.clauses(d)
	if p.at(0) == tokOpen {
		d.hasBody = true
		p.skipBalanced()
		if p.at(0) == kwBy && p.at(1) == kwMethod {
			p.i += 2
			p.skipBalanced()
		}
	}
	if parent != nil {
		parent.decls = append(parent.decls, d)
	}
}

// signature skips a result type or a returns list. A brace there always opens the body.
func (p *parser) signature() {
	for !p.done() {
		word := p.at(0)
		if word == tokOpen || clauseWords()[word] || declStarts()[word] || word == tokClose {
			return
		}
		if word == kwReturns || word == tokParen {
			if word == kwReturns {
				p.i++
			}
			p.skipBalanced()
			continue
		}
		if word == tokAngle {
			p.skipAngles()
			continue
		}
		p.i++
	}
}

// clauses reads the specification clauses of a callable.
func (p *parser) clauses(d *decl) {
	for !p.done() && clauseWords()[p.at(0)] {
		word := p.at(0)
		p.i++
		p.skipAttributes()
		expr := p.expression()
		switch word {
		case kwRequires:
			d.requires = append(d.requires, expr)
		case kwEnsures:
			d.ensures = append(d.ensures, expr)
		default:
		}
	}
}

// expression reads one clause expression. It stops at the next clause, at a declaration, at the
// brace that closes the module, or at a brace that follows a complete operand: the body.
func (p *parser) expression() []token {
	start := p.i
	depth := 0
	for !p.done() {
		word := p.at(0)
		if depth == 0 && (clauseWords()[word] || declStarts()[word] || word == tokClose) {
			break
		}
		if depth == 0 && word == tokOpen && p.i > start && endsOperand(p.toks[p.i-1]) {
			break
		}
		depth += nesting(word)
		p.i++
	}
	return p.toks[start:p.i]
}

func endsOperand(tok token) bool {
	switch tok.kind {
	case kindIdent:
		return !continuingWords()[tok.text]
	case kindNumber, kindString, kindChar:
		return true
	default:
		return tok.text == tokParenEnd || tok.text == tokBrackEnd || tok.text == tokClose
	}
}

func nesting(word lexeme) int {
	switch word {
	case tokOpen, attributeOpen, tokParen, tokBracket:
		return 1
	case tokClose, tokParenEnd, tokBrackEnd:
		return -1
	default:
		return 0
	}
}

// valued parses a const or a type and records whether it has a value or a definition.
func (p *parser) valued(parent *module) {
	d := &decl{kind: p.at(0), container: parent}
	p.i++
	p.skipAttributes()
	if !p.done() && p.toks[p.i].kind == kindIdent {
		d.name, d.line = string(p.at(0)), p.toks[p.i].line
		p.i++
	}
	depth := 0
	for !p.done() {
		word := p.at(0)
		if depth == 0 && (declStarts()[word] || word == tokClose) {
			break
		}
		if depth == 0 && (word == tokAssign || (d.kind == kwType && word == tokEquals)) {
			d.hasBody = true
		}
		depth += nesting(word)
		p.i++
	}
	if parent != nil {
		parent.decls = append(parent.decls, d)
	}
}

func (p *parser) skipAttributes() {
	for p.at(0) == attributeOpen {
		p.skipBalanced()
	}
}

// skipBalanced skips from an opening token to its matching close.
func (p *parser) skipBalanced() {
	depth := 0
	for !p.done() {
		depth += nesting(p.at(0))
		p.i++
		if depth <= 0 {
			return
		}
	}
}

func (p *parser) skipAngles() {
	depth := 0
	for !p.done() {
		switch p.at(0) {
		case tokAngle:
			depth++
		case tokAngleEnd:
			depth--
		default:
		}
		p.i++
		if depth <= 0 {
			return
		}
	}
}

// unquote strips the quotes of a plain string literal. Include paths have no escapes.
func unquote(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
}

// isSingleCall reports whether an expression is exactly one call of name.
func isSingleCall(expr []token, name string) bool {
	if len(expr) < 3 || string(expr[0].text) != name || expr[1].text != tokParen {
		return false
	}
	depth := 0
	for i := 1; i < len(expr); i++ {
		depth += nesting(expr[i].text)
		if depth == 0 {
			return i == len(expr)-1
		}
	}
	return false
}
