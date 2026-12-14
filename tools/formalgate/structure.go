package main

import (
	"regexp"
	"strings"
)

// The keywords and punctuation that the parser reads.
const (
	kwAbstract  lexeme = "abstract"
	kwCase      lexeme = "case"
	kwClass     lexeme = "class"
	kwCodata    lexeme = "codatatype"
	kwConst     lexeme = "const"
	kwDatatype  lexeme = "datatype"
	kwEnsures   lexeme = "ensures"
	kwFunction  lexeme = "function"
	kwGhost     lexeme = "ghost"
	kwImport    lexeme = "import"
	kwInclude   lexeme = "include"
	kwLemma     lexeme = "lemma"
	kwMatch     lexeme = "match"
	kwMethod    lexeme = "method"
	kwModule    lexeme = "module"
	kwNewtype   lexeme = "newtype"
	kwOpened    lexeme = "opened"
	kwPredicate lexeme = "predicate"
	kwRefines   lexeme = "refines"
	kwRequires  lexeme = "requires"
	kwReturns   lexeme = "returns"
	kwTrait     lexeme = "trait"
	kwTrue      lexeme = "true"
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
	tokAt       lexeme = "@"
	tokComma    lexeme = ","
)

// reservedTypePattern matches the type names that Dafny reserves by pattern: array, its numbered
// and nullable forms, and the bit-vector types such as bv8.
var reservedTypePattern = regexp.MustCompile(`^(array\d*\??|bv\d+)$`)

// separator joins the names of a module path and of a qualified declaration.
const separator = string(tokDot)

// callableKinds are the declarations that have a signature, clauses and an optional body.
func callableKinds() map[lexeme]bool {
	return map[lexeme]bool{kwMethod: true, kwLemma: true, kwFunction: true, kwPredicate: true}
}

// ghostKinds are the declarations that ghost may precede.
func ghostKinds() map[lexeme]bool {
	return map[lexeme]bool{kwFunction: true, kwPredicate: true, kwConst: true}
}

// allowedClauses are the specification clauses of the allowed subset.
func allowedClauses() map[lexeme]bool {
	return map[lexeme]bool{kwRequires: true, kwEnsures: true, "decreases": true}
}

// allowedAttributes are the attributes of the allowed subset. An axiom still needs an approval.
func allowedAttributes() map[lexeme]bool {
	return map[lexeme]bool{"axiom": true, "trigger": true, "induction": true}
}

// dafnyKeywords are the words of the Dafny 4.11.0 grammar, Dafny.atg: its keyword tokens and the
// words of its productions. A few of them, such as least and reveal, are names too in Dafny.
func dafnyKeywords() map[lexeme]bool {
	set := map[lexeme]bool{}
	for w := range strings.FieldsSeq(`ORDINAL abstract allocated array as assert assigned assume bool break by
		calc case char class codatatype colemma const constructor continue copredicate datatype
		decreases else ensures exists expect export extends false field for forall fresh function
		ghost greatest hide if imap import in include inductive int invariant is iset iterator label
		least lemma locals map match method modifies modify module multiset nameonly nat new newtype
		nonincreases null object object? old older opaque opened predicate print provides reads real
		refines replaceable replaces requires return returns reveal reveals seq set static string then
		this trait true twostate type unchanged var while witness yield yields`) {
		set[lexeme(w)] = true
	}
	return set
}

// allowedWords are the Dafny keywords of the allowed subset. Every other keyword fails the allow
// rule wherever it stands, in a body too, and so does a keyword that Dafny also takes as a name.
func allowedWords() map[lexeme]bool {
	allowed := map[lexeme]bool{}
	for _, set := range []map[lexeme]bool{callableKinds(), ghostKinds(), allowedClauses()} {
		for w := range set {
			allowed[w] = true
		}
	}
	for w := range strings.FieldsSeq(`include module abstract refines import opened ghost type datatype
		returns witness bool int nat char string real seq set multiset map true false if then else
		match case forall exists in var assert assume while invariant return as`) {
		allowed[lexeme(w)] = true
	}
	return allowed
}

// operandWords are the keywords that end an operand: the literals and the type names. Every
// other keyword before a brace makes it a display or a match block, never a body.
func operandWords() map[lexeme]bool {
	return map[lexeme]bool{
		kwTrue: true, "false": true, "bool": true, "int": true, "nat": true, "char": true,
		"string": true, "real": true,
	}
}

// declStarts are the words that end the previous declaration at module level.
func declStarts() map[lexeme]bool {
	return map[lexeme]bool{
		kwInclude: true, kwModule: true, kwImport: true, kwMethod: true, kwLemma: true, kwFunction: true,
		kwPredicate: true, "constructor": true, kwConst: true, kwType: true, kwDatatype: true,
		kwCodata: true, kwNewtype: true, kwClass: true, kwTrait: true, "iterator": true, kwGhost: true,
		"static": true, "opaque": true, "twostate": true, "least": true, "greatest": true, kwAbstract: true,
		"export": true,
	}
}

// clauseWords start a specification clause.
func clauseWords() map[lexeme]bool {
	return map[lexeme]bool{kwRequires: true, kwEnsures: true, "modifies": true, "decreases": true, "reads": true}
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

// rejection is a form outside the allowed subset, at its first token.
type rejection struct {
	line   int
	word   lexeme
	reason string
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

// module is one top-level Dafny module.
type module struct {
	name     string
	abstract bool
	refines  string
	file     string
	start    position
	end      position
	decls    []*decl
	imports  []importRef
}

// sourceFile is one parsed Dafny file.
type sourceFile struct {
	name     string
	src      string
	tokens   []token
	includes []include
	modules  []*module
	rejected []rejection
}

// moduleAt returns the module that contains the position, or nil.
func (f *sourceFile) moduleAt(p position) *module {
	for _, m := range f.modules {
		if m.start.atOrBefore(p) && p.atOrBefore(m.end) {
			return m
		}
	}
	return nil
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
	p.checkWords()
	return f
}

func (p *parser) at(offset int) lexeme {
	if p.i+offset < len(p.toks) {
		return p.toks[p.i+offset].text
	}
	return ""
}

func (p *parser) done() bool { return p.i >= len(p.toks) }

// items parses declarations until the end of the file or the brace that closes parent. A form
// outside the allowed subset is rejected, so no token is skipped unread.
func (p *parser) items(parent *module) {
	for !p.done() {
		switch {
		case p.at(0) == tokClose && parent != nil:
			return
		case parent == nil:
			p.topItem()
		default:
			p.item(parent)
		}
	}
}

// topItem parses an include directive or a module, the only forms outside every module.
func (p *parser) topItem() {
	switch {
	case p.at(0) == kwInclude && p.i+1 < len(p.toks) && p.toks[p.i+1].kind == kindString:
		p.include()
	case p.at(0) == kwModule:
		p.module(false)
	case p.at(0) == kwAbstract && p.at(1) == kwModule:
		p.i++
		p.module(true)
	default:
		p.reject("only include directives and modules stand outside every module")
	}
}

// item parses one declaration of the allowed subset inside a module.
func (p *parser) item(parent *module) {
	switch word := p.at(0); {
	case word == kwImport:
		p.importDecl(parent)
	case word == kwGhost && ghostKinds()[p.at(1)]:
		p.i++
	case callableKinds()[word]:
		p.callable(parent)
	case word == kwConst || word == kwType:
		p.valued(parent)
	case word == kwDatatype:
		p.datatype()
	default:
		p.reject("the form is outside the allowed subset")
	}
}

// reject records the form at the cursor and skips it, up to the next declaration at this level.
func (p *parser) reject(reason string) {
	p.file.rejected = append(p.file.rejected, rejection{p.toks[p.i].line, p.at(0), reason})
	if nesting(p.at(0)) > 0 {
		p.skipBalanced()
	} else {
		p.i++
	}
	depth := 0
	for !p.done() {
		word := p.at(0)
		if depth == 0 && (declStarts()[word] || word == tokClose) {
			return
		}
		depth += nesting(word)
		p.i++
	}
}

// checkWords reads every token of the file, bodies and values included. It rejects each Dafny
// keyword outside the allowed subset, each attribute outside it, and the @ attribute form. The
// token rule owns expect and print.
func (p *parser) checkWords() {
	for i, tok := range p.toks {
		var reason string
		switch {
		case tok.text == attributeOpen && (i+1 >= len(p.toks) || !allowedAttributes()[p.toks[i+1].text]):
			reason = "the attribute is outside the allowed subset"
		case tok.text == tokAt:
			reason = "the @ attribute form is outside the allowed subset"
		case tok.kind == kindIdent && isKeyword(tok.text) && !allowedWords()[tok.text] &&
			!forbiddenWords()[tok.text]:
			reason = "the keyword is outside the allowed subset"
		default:
			continue
		}
		p.file.rejected = append(p.file.rejected, rejection{tok.line, tok.text, reason})
	}
}

// isKeyword reports whether Dafny reserves the word, by its grammar or by a type name pattern.
func isKeyword(word lexeme) bool {
	return dafnyKeywords()[word] || reservedTypePattern.MatchString(string(word))
}

// include records an include directive and its path. The path is the text of the string: a
// string with an escape or a doubled quote is outside the subset, so no decoding can differ from
// Dafny's.
func (p *parser) include() {
	lit := string(p.at(1))
	body, verbatim := strings.CutPrefix(lit, verbatimOpen)
	body = strings.TrimSuffix(strings.TrimPrefix(body, `"`), `"`)
	if (!verbatim && strings.Contains(body, `\`)) || strings.Contains(body, `"`) {
		p.reject("an include names its file with no escape and no doubled quote")
		return
	}
	p.file.includes = append(p.file.includes, include{path: body, line: p.toks[p.i].line})
	p.i += 2
}

// module parses module Name [refines Name] { ... }. A module has a plain name, and the module
// it refines has one too.
func (p *parser) module(abstract bool) {
	start := p.toks[p.i]
	p.i++
	p.skipAttributes()
	m := &module{abstract: abstract, file: p.file.name, start: position{start.line, start.col}}
	if m.name = p.name(); m.name == "" {
		p.reject("a module has a plain name")
		return
	}
	if p.at(0) == kwRefines {
		p.i++
		if m.refines = p.name(); m.refines == "" {
			p.reject("a module refines a module by its plain name")
			return
		}
	}
	if p.at(0) != tokOpen {
		p.reject("a module name is followed by its body")
		return
	}
	p.file.modules = append(p.file.modules, m)
	p.i++
	p.items(m)
	if !p.done() {
		m.end = position{p.toks[p.i].line, p.toks[p.i].col}
		p.i++
	}
}

// name reads one identifier that no dot follows, or returns "" and reads nothing.
func (p *parser) name() string {
	if p.done() || p.toks[p.i].kind != kindIdent || p.at(1) == tokDot {
		return ""
	}
	p.i++
	return string(p.at(-1))
}

// importDecl parses import [opened] Name, with no alias.
func (p *parser) importDecl(parent *module) {
	line := p.toks[p.i].line
	p.i++
	if p.at(0) == kwOpened {
		p.i++
	}
	target := p.name()
	if target == "" || p.at(0) == tokEquals || p.at(0) == tokColon {
		p.reject("an import names one module, with no alias")
		return
	}
	parent.imports = append(parent.imports, importRef{target: target, line: line})
}

// datatype parses a datatype with its constructors. A member block is outside the subset.
func (p *parser) datatype() {
	p.i++
	p.skipAttributes()
	depth := 0
	for !p.done() {
		word := p.at(0)
		if depth == 0 && (declStarts()[word] || word == tokClose) {
			return
		}
		if depth == 0 && word == tokOpen {
			p.reject("a datatype has no member block")
			return
		}
		depth += nesting(word)
		p.i++
	}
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
	}
	p.record(d)
}

// declaration reads the keyword, the attributes and the name of a declaration.
func (p *parser) declaration(parent *module) *decl {
	d := &decl{kind: p.at(0), container: parent}
	p.i++
	p.skipAttributes()
	if !p.done() && p.toks[p.i].kind == kindIdent {
		d.name, d.line = string(p.at(0)), p.toks[p.i].line
		p.i++
	}
	return d
}

// record adds a declaration to its module.
func (p *parser) record(d *decl) {
	d.container.decls = append(d.container.decls, d)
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

// clauses reads the specification clauses of a callable. A reads or modifies clause is outside
// the subset.
func (p *parser) clauses(d *decl) {
	for !p.done() && clauseWords()[p.at(0)] {
		word := p.at(0)
		if !allowedClauses()[word] {
			p.reject("the clause is outside the allowed subset")
			return
		}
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
// brace that closes the module, or at a brace that follows a complete operand: the body. A match
// takes the first such brace at its own depth as its block, unless a case comes first.
func (p *parser) expression() []token {
	s := &clauseScan{start: p.i, generic: map[int]bool{}}
	for !p.done() && !s.ends(p) {
		word := p.at(0)
		if word == kwMatch {
			s.matches = append(s.matches, s.depth)
		}
		s.depth += nesting(word)
		p.i++
	}
	return p.toks[s.start:p.i]
}

// clauseScan is the state of one clause expression: its nesting depth, the depths of the match
// expressions whose block or first case is still to come, and the > tokens that close type
// arguments.
type clauseScan struct {
	start   int
	depth   int
	matches []int
	generic map[int]bool
}

// noteTypeArguments records the > that closes type arguments starting at the cursor, so that a
// brace after it can open a body, as after any other operand.
func (s *clauseScan) noteTypeArguments(p *parser) {
	if p.at(0) == tokAngle && p.i > s.start && isTypeName(p.toks[p.i-1]) {
		if end := typeListEnd(p.toks, p.i); end > 0 {
			s.generic[end] = true
		}
	}
}

// ends reports whether the clause ends at the parser's cursor.
func (s *clauseScan) ends(p *parser) bool {
	word := p.at(0)
	if s.depth == 0 && (clauseWords()[word] || declStarts()[word] || word == tokClose) {
		return true
	}
	s.noteTypeArguments(p)
	block := word == tokOpen && p.i > s.start && (endsOperand(p.toks[p.i-1]) || s.generic[p.i-1])
	if n := len(s.matches); n > 0 && s.matches[n-1] == s.depth && (block || word == kwCase) {
		s.matches, block = s.matches[:n-1], false
	}
	return s.depth == 0 && block
}

// typeListEnd returns the index of the > that closes a type argument list <T, U<V>> at i, or -1
// when the tokens there are not one. A type is a name, dotted names and type arguments only: a
// stricter form than the one Dafny uses to read type arguments, so the gate never takes a > for
// the end of type arguments where Dafny takes it for a comparison.
func typeListEnd(toks []token, i int) int {
	for {
		j := typeEnd(toks, i+1)
		if j < 0 || j >= len(toks) {
			return -1
		}
		switch toks[j].text {
		case tokAngleEnd:
			return j
		case tokComma:
			i = j
		default:
			return -1
		}
	}
}

// typeEnd returns the index after the type at i, or -1.
func typeEnd(toks []token, i int) int {
	if i >= len(toks) || !isTypeName(toks[i]) {
		return -1
	}
	i++
	for i+1 < len(toks) && toks[i].text == tokDot && toks[i+1].kind == kindIdent && !isKeyword(toks[i+1].text) {
		i += 2
	}
	if i < len(toks) && toks[i].text == tokAngle {
		end := typeListEnd(toks, i)
		if end < 0 {
			return -1
		}
		return end + 1
	}
	return i
}

// isTypeName reports whether a token names a type: a name that is not a keyword, or a type
// keyword of the subset.
func isTypeName(tok token) bool {
	return tok.kind == kindIdent && (!isKeyword(tok.text) || typeWords()[tok.text])
}

// typeWords are the type keywords of the subset.
func typeWords() map[lexeme]bool {
	return map[lexeme]bool{
		"bool": true, "int": true, "nat": true, "char": true, "string": true, "real": true,
		"seq": true, "set": true, "multiset": true, "map": true,
	}
}

// endsOperand reports whether a token can end an operand, so that a brace after it opens a body
// or a match block. A keyword ends one only when it is a literal or a type name.
func endsOperand(tok token) bool {
	switch tok.kind {
	case kindIdent:
		return !isKeyword(tok.text) || operandWords()[tok.text]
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
