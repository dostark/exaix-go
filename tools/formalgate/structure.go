package main

import "strings"

// The keywords and punctuation that the parser reads.
const (
	kwAbstract  lexeme = "abstract"
	kwBy        lexeme = "by"
	kwClass     lexeme = "class"
	kwCodata    lexeme = "codatatype"
	kwConst     lexeme = "const"
	kwDatatype  lexeme = "datatype"
	kwEnsures   lexeme = "ensures"
	kwImport    lexeme = "import"
	kwInclude   lexeme = "include"
	kwLemma     lexeme = "lemma"
	kwMethod    lexeme = "method"
	kwModule    lexeme = "module"
	kwNewtype   lexeme = "newtype"
	kwOpened    lexeme = "opened"
	kwRefines   lexeme = "refines"
	kwRequires  lexeme = "requires"
	kwReturns   lexeme = "returns"
	kwTrait     lexeme = "trait"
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
	return map[lexeme]bool{
		kwMethod: true, kwLemma: true, "function": true, "predicate": true, "constructor": true, "iterator": true,
	}
}

// ownerWords declare a type whose brace block holds member declarations.
func ownerWords() map[lexeme]bool {
	return map[lexeme]bool{kwClass: true, kwTrait: true, kwDatatype: true, kwCodata: true, kwNewtype: true}
}

// declStarts are the words that end the previous declaration at module level.
func declStarts() map[lexeme]bool {
	return map[lexeme]bool{
		kwInclude: true, kwModule: true, kwImport: true, kwMethod: true, kwLemma: true, "function": true,
		"predicate": true, "constructor": true, kwConst: true, kwType: true, kwDatatype: true,
		kwCodata: true, kwNewtype: true, kwClass: true, kwTrait: true, "iterator": true, "ghost": true,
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
	owner     string
	line      int
	col       int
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
	decls    []*decl
	outside  []int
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
	file  *sourceFile
	toks  []token
	i     int
	owner string
}

func parseFile(name, src string) *sourceFile {
	f := &sourceFile{name: name, src: src, tokens: tokenize(src)}
	p := &parser{file: f, toks: f.tokens}
	p.items(nil, false)
	return f
}

func (p *parser) at(offset int) lexeme {
	if p.i+offset < len(p.toks) {
		return p.toks[p.i+offset].text
	}
	return ""
}

func (p *parser) done() bool { return p.i >= len(p.toks) }

// items parses declarations until the end of the file or the brace that closes parent or the
// member block. A brace at this level opens the member block of the type that ownerWords names.
func (p *parser) items(parent *module, inBlock bool) {
	var state itemState
	for !p.done() {
		if p.at(0) == tokClose && (parent != nil || inBlock) {
			return
		}
		p.item(parent, inBlock, &state)
	}
}

// itemState holds the modifier and the type name that precede a module or a member block.
type itemState struct {
	abstract bool
	owner    string
}

// item parses one declaration, or skips one token that starts none.
func (p *parser) item(parent *module, inBlock bool, state *itemState) {
	name, next, isType := p.typeName()
	switch word := p.at(0); {
	case isType:
		state.owner = name
		if parent == nil && !inBlock {
			p.file.outside = append(p.file.outside, p.toks[p.i].line)
		}
		p.i = next
	case word == attributeOpen:
		p.skipBalanced()
	case word == kwAbstract:
		state.abstract = true
		p.i++
	case word == kwInclude:
		p.include()
	case word == kwModule:
		p.module(parent, state.abstract)
		state.abstract = false
	case word == kwImport:
		p.importDecl(parent)
	case callableKinds()[word]:
		p.callable(parent)
	case word == kwConst || word == kwType:
		p.valued(parent)
	case word == tokOpen:
		p.memberBlock(parent, state.owner)
		state.owner = ""
	default:
		p.i++
	}
}

// typeName returns the name of the class, trait or datatype that the next tokens declare, past
// the attributes between the keyword and the name, and the index of the token after the name.
func (p *parser) typeName() (name string, next int, ok bool) {
	if !ownerWords()[p.at(0)] {
		return "", 0, false
	}
	start := p.i
	defer func() { p.i = start }()
	p.i++
	p.skipAttributes()
	if p.done() || p.toks[p.i].kind != kindIdent {
		return "", 0, false
	}
	return string(p.at(0)), p.i + 1, true
}

// include records an include directive and its decoded path.
func (p *parser) include() {
	if p.i+1 < len(p.toks) && p.toks[p.i+1].kind == kindString {
		p.file.includes = append(p.file.includes, include{path: decodeString(p.at(1)), line: p.toks[p.i].line})
		p.i++
	}
	p.i++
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
	p.items(m, false)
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
	if parent == nil {
		p.file.outside = append(p.file.outside, line)
		return
	}
	parent.imports = append(parent.imports, importRef{target: target, line: line})
}

// callable parses a method, lemma, function, predicate or constructor.
func (p *parser) callable(parent *module) {
	d := p.declaration(parent)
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
	p.record(d)
}

// memberBlock parses the members of a class, trait or datatype as declarations of the module,
// owned by the type.
func (p *parser) memberBlock(parent *module, owner string) {
	p.i++
	outer := p.owner
	p.owner = owner
	p.items(parent, true)
	p.owner = outer
	if p.at(0) == tokClose {
		p.i++
	}
}

// declaration reads the keyword, the attributes and the name of a declaration.
func (p *parser) declaration(parent *module) *decl {
	d := &decl{kind: p.at(0), container: parent, owner: p.owner}
	p.i++
	p.skipAttributes()
	if !p.done() && p.toks[p.i].kind == kindIdent {
		d.name, d.line, d.col = string(p.at(0)), p.toks[p.i].line, p.toks[p.i].col
		p.i++
	}
	return d
}

// record adds a declaration to its module and to the file.
func (p *parser) record(d *decl) {
	p.file.decls = append(p.file.decls, d)
	if d.container == nil {
		p.file.outside = append(p.file.outside, d.line)
		return
	}
	d.container.decls = append(d.container.decls, d)
}

// local returns the name of a declaration inside its module: Type.Name for a member.
func (d *decl) local() string {
	if d.owner == "" {
		return d.name
	}
	return d.owner + separator + d.name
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
	d := p.declaration(parent)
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
	p.record(d)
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

// decodeString returns the value of a string literal: a plain one with its escapes, or a
// verbatim one, in which a doubled quote stands for one quote. An escape that it does not know
// stays as written, so the include names no file of the folder.
func decodeString(lit lexeme) string {
	s := string(lit)
	if body, ok := strings.CutPrefix(s, verbatimOpen); ok {
		return strings.ReplaceAll(strings.TrimSuffix(body, `"`), `""`, `"`)
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
	return stringEscapes().Replace(s)
}

// stringEscapes decodes the single-character escapes of a plain string literal.
func stringEscapes() *strings.Replacer {
	return strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\'`, `'`)
}

// isSingleCall reports whether an expression is exactly one call of name, inside any number of
// parentheses.
func isSingleCall(expr []token, name string) bool {
	for len(expr) > 2 && expr[0].text == tokParen && closes(expr) {
		expr = expr[1 : len(expr)-1]
	}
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

// closes reports whether the first token's parenthesis closes at the last token.
func closes(expr []token) bool {
	depth := 0
	for i, tok := range expr {
		depth += nesting(tok.text)
		if depth == 0 {
			return i == len(expr)-1
		}
	}
	return false
}

// declAt returns the declaration whose name token is at line and col, when it has name.
func (f *sourceFile) declAt(line, col int, name string) *decl {
	for _, d := range f.decls {
		if d.line == line && d.col == col && d.name == name {
			return d
		}
	}
	return nil
}

// qualified returns the full name of a declaration: its module path, its type and its name.
// A declaration of the default module has no module path.
func (d *decl) qualified() string {
	if d.container == nil {
		return d.local()
	}
	return d.container.path + separator + d.local()
}
