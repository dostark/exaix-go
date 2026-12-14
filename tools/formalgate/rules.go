package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// checkID names the rule of make verify that a problem breaks.
type checkID string

// The rules of make verify, in the order the report prints them.
const (
	checkStructure    checkID = "structure"
	checkAllow        checkID = "allow"
	checkFolder       checkID = "folder"
	checkInclude      checkID = "include"
	checkImport       checkID = "import"
	checkToken        checkID = "token"
	checkAbstractBody checkID = "abstract-body"
	checkWitness      checkID = "witness"
	checkLock         checkID = "lock"
	checkVersion      checkID = "version"
	checkVerify       checkID = "verify"
	checkWitnessProof checkID = "witness-proof"
	checkAudit        checkID = "audit"
	checkApproval     checkID = "approval"
	checkGenerated    checkID = "generated"
)

// Names.
const (
	dafnySuffix     = ".dfy"
	modelSuffix     = "Model"
	contractsSuffix = "Contracts"
	implSuffix      = "Impl"
	preSuffix       = "Pre"
	witnessSuffix   = "Witness"
	parentDir       = ".."
)

// entryName is the method name that Dafny takes as a program entry point.
const entryName lexeme = "Main"

// forbiddenWords are statements whose generated Go reaches host output or a halt.
func forbiddenWords() map[lexeme]bool {
	return map[lexeme]bool{"expect": true, "print": true}
}

// problem is one broken rule.
type problem struct {
	check   checkID
	file    string
	line    int
	message string
}

func (p problem) String() string {
	where := p.file
	if p.line > 0 {
		where = fmt.Sprintf("%s:%d", p.file, p.line)
	}
	if where == "" {
		return fmt.Sprintf("%s: %s", p.check, p.message)
	}
	return fmt.Sprintf("%s: %s: %s", p.check, where, p.message)
}

// component is the dafny folder of one formal component and the roles of its modules. Name is
// the folder that holds the dafny folder: the component's name.
type component struct {
	dir       string
	name      string
	folder    string
	files     []string
	sources   map[string]*sourceFile
	model     *module
	contracts *module
	impl      *module
}

// loadComponent reads the dafny folder through an os.Root, so no read leaves it. A folder entry
// that is not a regular .dfy file is a problem and is not read: the fixed argument vector passes
// only the regular .dfy files.
func loadComponent(dir string) (*component, []problem, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("open the dafny folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, fmt.Errorf("read the dafny folder: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve the dafny folder: %w", err)
	}
	linked, err := linkProblems(abs)
	if err != nil || len(linked) > 0 {
		return &component{dir: dir}, linked, err
	}
	comp := &component{
		dir: dir, name: filepath.Base(filepath.Dir(abs)), folder: filepath.Base(abs),
		sources: map[string]*sourceFile{},
	}
	var problems []problem
	for _, entry := range entries {
		name := entry.Name()
		info, err := root.Lstat(name)
		if err != nil {
			return nil, nil, fmt.Errorf("stat %s: %w", name, err)
		}
		if !info.Mode().IsRegular() || filepath.Ext(name) != dafnySuffix {
			problems = append(problems, problem{checkFolder, name, 0, "the dafny folder holds only regular .dfy files"})
			continue
		}
		src, err := root.ReadFile(name)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", name, err)
		}
		comp.files = append(comp.files, name)
		comp.sources[name] = parseFile(name, string(src))
	}
	slices.Sort(comp.files)
	if rejected := comp.allowProblems(); len(rejected) > 0 {
		return comp, append(problems, rejected...), nil
	}
	return comp, append(problems, comp.assignRoles()...), nil
}

// linkProblems reports a dafny folder or a component folder that is not a plain folder, such as
// a symbolic link: os.Root would follow it out of the component.
func linkProblems(abs string) ([]problem, error) {
	for _, path := range []string{abs, filepath.Dir(abs)} {
		info, err := os.Lstat(path) // #nosec G703 -- the folder that the caller names, checked before any read
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", filepath.Base(path), err)
		}
		if !info.IsDir() {
			return []problem{{
				checkFolder, filepath.Base(path), 0, "the component folder and its dafny folder are plain folders",
			}}, nil
		}
	}
	return nil, nil
}

// allowProblems reports each form outside the allowed subset. Any one stops the check: the other
// rules read only the subset.
func (c *component) allowProblems() []problem {
	var problems []problem
	for _, name := range c.files {
		for _, r := range c.sources[name].rejected {
			problems = append(problems, problem{checkAllow, name, r.line, fmt.Sprintf("%s: %s", r.reason, r.word)})
		}
	}
	return problems
}

// topModules sorts the top-level modules into models, abstract modules and refining modules.
func (c *component) topModules() (models, contracts, impls []*module) {
	for _, name := range c.files {
		for _, m := range c.sources[name].modules {
			switch {
			case m.abstract && strings.HasSuffix(m.name, contractsSuffix):
				contracts = append(contracts, m)
			case !m.abstract && strings.HasSuffix(m.name, modelSuffix):
				models = append(models, m)
			case m.refines != "":
				impls = append(impls, m)
			}
		}
	}
	return models, contracts, impls
}

// assignRoles finds the model module, the abstract module and the refining module by name and
// checks the files of the component. It sets no role when it reports a problem, so the check
// stops there.
func (c *component) assignRoles() []problem {
	models, contracts, impls := c.topModules()
	if len(models) != 1 || len(contracts) != 1 || len(impls) > 1 {
		return []problem{{checkStructure, "", 0, fmt.Sprintf("want one model module, one abstract module and "+
			"at most one refining module, found %d, %d and %d", len(models), len(contracts), len(impls))}}
	}
	model, abstract := models[0], contracts[0]
	prefix := strings.TrimSuffix(abstract.name, contractsSuffix)
	if model.name != prefix+modelSuffix {
		return []problem{{
			checkStructure, model.file, model.start.line,
			fmt.Sprintf("the model module of %s is named %s", abstract.name, prefix+modelSuffix),
		}}
	}
	if p := c.filesProblem(prefix, model, abstract, impls); p != nil {
		return []problem{*p}
	}
	for _, m := range impls {
		if m.refines != abstract.name || m.name != prefix+implSuffix {
			return []problem{{
				checkStructure, m.file, m.start.line,
				fmt.Sprintf("%s refines %s; the refining module is %s and refines %s",
					m.name, m.refines, prefix+implSuffix, abstract.name),
			}}
		}
		c.impl = m
	}
	c.model, c.contracts = model, abstract
	return nil
}

// filesProblem checks the files of the component: the folder <component>/dafny, modules named
// after the component, the model copy <component>.dfy, no refinement of the model or the
// abstract module, and each role module alone in its file. A refined or shared module would
// bring text into the contract that the lock does not hash.
func (c *component) filesProblem(prefix string, model, abstract *module, impls []*module) *problem {
	switch {
	case c.folder != dafnyFolder:
		return &problem{checkStructure, "", 0, "the Dafny files of a component are in a folder named " + dafnyFolder}
	case !strings.EqualFold(prefix, c.name):
		return &problem{checkStructure, abstract.file, abstract.start.line, fmt.Sprintf(
			"the modules of component %s are named after it, not %s", c.name, prefix)}
	case model.file != c.name+dafnySuffix:
		return &problem{checkStructure, model.file, model.start.line, fmt.Sprintf(
			"the model module %s is in %s", model.name, c.name+dafnySuffix)}
	}
	for _, name := range c.files {
		for _, m := range c.sources[name].modules {
			if m.abstract && m != abstract {
				return &problem{checkStructure, m.file, m.start.line, fmt.Sprintf(
					"%s is the only abstract module, not %s: Dafny reports nothing for a bodyless lemma of an "+
						"abstract module", abstract.name, m.name)}
			}
		}
	}
	for _, m := range []*module{model, abstract} {
		if m.refines != "" {
			return &problem{checkStructure, m.file, m.start.line, fmt.Sprintf(
				"%s refines no module, not %s", m.name, m.refines)}
		}
	}
	for _, m := range append([]*module{model, abstract}, impls...) {
		if len(c.sources[m.file].modules) != 1 {
			return &problem{checkStructure, m.file, m.start.line, m.name + " is the only module of its file"}
		}
	}
	return nil
}

// staticProblems runs every rule that needs no Dafny tool.
func (c *component) staticProblems(lock map[string]string) []problem {
	var problems []problem
	problems = append(problems, c.includeProblems()...)
	problems = append(problems, c.importProblems()...)
	problems = append(problems, c.tokenProblems()...)
	problems = append(problems, c.bodyProblems()...)
	problems = append(problems, c.witnessProblems()...)
	return append(problems, c.lockProblems(lock)...)
}

// includeProblems checks that every include stays in the folder, that the model copy includes
// nothing and that the abstract module's file includes only the model copy.
func (c *component) includeProblems() []problem {
	var problems []problem
	for _, name := range c.files {
		for _, inc := range c.sources[name].includes {
			target, inside := c.resolve(inc.path)
			switch {
			case !inside:
				problems = append(problems, problem{
					checkInclude, name, inc.line,
					fmt.Sprintf("include %q leaves the dafny folder", inc.path),
				})
			case c.sources[target] == nil:
				problems = append(problems, problem{
					checkInclude, name, inc.line,
					fmt.Sprintf("include %q names no regular .dfy file of the folder", inc.path),
				})
			case name == c.model.file:
				problems = append(problems, problem{checkInclude, name, inc.line, "the model copy includes no file"})
			case name == c.contracts.file && target != c.model.file:
				problems = append(problems, problem{
					checkInclude, name, inc.line,
					fmt.Sprintf("the abstract module includes only the model copy, not %q", inc.path),
				})
			}
		}
	}
	return problems
}

// resolve maps an include path to a folder file name, and reports whether it stays inside.
func (c *component) resolve(path string) (string, bool) {
	if filepath.IsAbs(path) {
		return "", false
	}
	rel := filepath.Clean(path)
	if rel == parentDir || strings.HasPrefix(rel, parentDir+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) {
		return "", false
	}
	return rel, true
}

// importProblems checks that the model imports nothing and that the abstract module imports
// only the model. Every file of the folder is on the command line, so an import alone can
// reach a module of any of them.
func (c *component) importProblems() []problem {
	var problems []problem
	for _, name := range c.files {
		for _, m := range c.sources[name].modules {
			for _, imp := range m.imports {
				switch {
				case m == c.model:
					problems = append(problems, problem{
						checkImport, name, imp.line,
						"the model imports nothing, not " + imp.target,
					})
				case m == c.contracts && imp.target != c.model.name:
					problems = append(problems, problem{
						checkImport, name, imp.line,
						fmt.Sprintf("the abstract module imports only %s, not %s", c.model.name, imp.target),
					})
				}
			}
		}
	}
	return problems
}

// tokenProblems rejects the statements expect and print, and a method
// named Main, in every file. Comments and strings are not tokens, so they cannot match.
func (c *component) tokenProblems() []problem {
	var problems []problem
	for _, name := range c.files {
		toks := c.sources[name].tokens
		for i, tok := range toks {
			afterAttribute := i > 0 && toks[i-1].text == attributeOpen
			switch {
			case !afterAttribute && tok.kind == kindIdent && forbiddenWords()[tok.text]:
				problems = append(problems, problem{
					checkToken, name, tok.line,
					fmt.Sprintf("%s is not allowed in a formal component", tok.text),
				})
			case tok.text == kwMethod && methodName(toks[i+1:]) == entryName:
				problems = append(problems, problem{
					checkToken, name, tok.line,
					"a method named Main is not allowed in a formal component",
				})
			}
		}
	}
	return problems
}

// methodName returns the name that follows a method keyword, past its attributes.
func methodName(rest []token) lexeme {
	p := &parser{toks: rest}
	p.skipAttributes()
	return p.at(0)
}

// bodyProblems checks that only the methods of the abstract module have no body.
func (c *component) bodyProblems() []problem {
	var problems []problem
	for _, d := range c.contracts.decls {
		if d.kind != kwMethod && !d.hasBody {
			problems = append(problems, problem{
				checkAbstractBody, c.contracts.file, d.line,
				fmt.Sprintf("%s %s of the abstract module has no body or value", d.kind, d.name),
			})
		}
	}
	return problems
}

// witnessProblems checks each method's precondition predicate and its witness lemma.
func (c *component) witnessProblems() []problem {
	var problems []problem
	byName := map[string]*decl{}
	for _, d := range c.contracts.decls {
		byName[d.name] = d
	}
	for _, d := range c.contracts.decls {
		if d.kind == kwMethod {
			problems = append(problems, methodWitnessProblems(c.contracts, d, byName)...)
		}
	}
	return problems
}

// methodWitnessProblems checks the precondition predicate and the witness lemma of one method.
func methodWitnessProblems(m *module, d *decl, byName map[string]*decl) []problem {
	var problems []problem
	report := func(msg string) {
		problems = append(problems, problem{checkWitness, m.file, d.line, msg})
	}
	pre, witness := d.name+preSuffix, d.name+witnessSuffix
	if len(d.requires) != 1 || !isSingleCall(d.requires[0], pre) {
		report(fmt.Sprintf("the requires clause of %s is one call of %s", d.name, pre))
	}
	if p := byName[pre]; p == nil || p.kind != kwPredicate {
		report("the abstract module declares no predicate " + pre)
	}
	w := byName[witness]
	switch {
	case w == nil || w.kind != kwLemma:
		report("the abstract module declares no lemma " + witness)
	case w.params || len(w.requires) != 0:
		report(witness + " has no parameters and no requires clause")
	case len(w.ensures) != 1 || !isSingleCall(w.ensures[0], pre):
		report(fmt.Sprintf("the one ensures clause of %s is a single call of %s", witness, pre))
	case !w.hasBody:
		report(witness + " has a body: without one it is an axiom")
	}
	return problems
}

// witnessNames returns the qualified witness lemma of each method of the abstract module.
func (c *component) witnessNames() []string {
	var names []string
	for _, d := range c.contracts.decls {
		if d.kind == kwMethod {
			names = append(names, c.contracts.name+separator+d.name+witnessSuffix)
		}
	}
	return names
}

// lockedFiles are the files whose canonical digests the lock holds.
func (c *component) lockedFiles() []string {
	files := []string{c.model.file}
	if c.contracts.file != c.model.file {
		files = append(files, c.contracts.file)
	}
	return files
}

// digests returns the canonical digest of each locked file.
func (c *component) digests() map[string]string {
	out := map[string]string{}
	for _, name := range c.lockedFiles() {
		out[name] = digest(c.sources[name].src)
	}
	return out
}

// lockProblems compares the canonical digests with the lock. A nil lock checks nothing.
func (c *component) lockProblems(lock map[string]string) []problem {
	if lock == nil {
		return nil
	}
	var problems []problem
	got := c.digests()
	for _, name := range c.lockedFiles() {
		if lock[name] != got[name] {
			problems = append(problems, problem{
				checkLock, name, 0,
				"the canonical digest differs from the lock: a contract change needs a contract amendment",
			})
		}
	}
	return problems
}
