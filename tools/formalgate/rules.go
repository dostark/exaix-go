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

// forbiddenAttributes are attributes that leave the proof or give the component an entry point.
func forbiddenAttributes() map[lexeme]bool {
	return map[lexeme]bool{"extern": true, "print": true, "main": true}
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

// component is the dafny folder of one formal component and the roles of its modules.
type component struct {
	dir       string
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
	comp := &component{dir: dir, sources: map[string]*sourceFile{}}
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
	return comp, append(problems, comp.assignRoles()...), nil
}

// topModules sorts the top-level modules into models, abstract modules and refining modules.
func (c *component) topModules() (models, contracts, impls []*module) {
	for _, name := range c.files {
		for _, m := range c.sources[name].modules {
			switch {
			case m.parent != nil:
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

// assignRoles finds the model module, the abstract module and the refining module by name.
// It sets no role when it reports a problem, so the check stops there.
func (c *component) assignRoles() []problem {
	var outside []problem
	for _, name := range c.files {
		for _, line := range c.sources[name].outside {
			outside = append(outside, problem{checkStructure, name, line, "a declaration is outside every module"})
		}
	}
	if len(outside) > 0 {
		return outside
	}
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
				case m.within(c.model):
					problems = append(problems, problem{
						checkImport, name, imp.line,
						"the model imports nothing, not " + imp.target,
					})
				case m.within(c.contracts) && imp.target != c.model.name:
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

// tokenProblems rejects expect, print, the extern, print and main attributes, and a method
// named Main, in every file. Comments and strings are not tokens, so they cannot match.
func (c *component) tokenProblems() []problem {
	var problems []problem
	for _, name := range c.files {
		toks := c.sources[name].tokens
		for i, tok := range toks {
			afterAttribute := i > 0 && toks[i-1].text == attributeOpen
			switch {
			case afterAttribute && forbiddenAttributes()[tok.text]:
				problems = append(problems, problem{
					checkToken, name, tok.line,
					fmt.Sprintf("attribute {:%s} is not allowed in a formal component", tok.text),
				})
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

// contractModules returns the abstract module and every module nested in it.
func (c *component) contractModules() []*module {
	var modules []*module
	for _, m := range c.sources[c.contracts.file].modules {
		if m.within(c.contracts) {
			modules = append(modules, m)
		}
	}
	return modules
}

// bodyProblems checks that only the methods of the abstract module have no body. Members of
// classes, traits and datatypes count, and so do nested modules.
func (c *component) bodyProblems() []problem {
	var problems []problem
	for _, m := range c.contractModules() {
		for _, d := range m.decls {
			if d.kind != kwMethod && !d.hasBody {
				problems = append(problems, problem{
					checkAbstractBody, m.file, d.line,
					fmt.Sprintf("%s %s of the abstract module has no body or value", d.kind, d.local()),
				})
			}
		}
	}
	return problems
}

// witnessProblems checks each method's precondition predicate and its witness lemma, in every
// module within the abstract module. The predicate and the lemma belong to the same module and
// the same type as the method.
func (c *component) witnessProblems() []problem {
	var problems []problem
	for _, m := range c.contractModules() {
		byName := map[string]*decl{}
		for _, d := range m.decls {
			byName[d.local()] = d
		}
		for _, d := range m.decls {
			if d.kind == kwMethod {
				problems = append(problems, methodWitnessProblems(m, d, byName)...)
			}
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
	prefix := ""
	if d.owner != "" {
		prefix = d.owner + separator
	}
	if len(d.requires) != 1 || !isSingleCall(d.requires[0], pre) {
		report(fmt.Sprintf("the requires clause of %s is one call of %s", d.local(), pre))
	}
	if byName[prefix+pre] == nil {
		report("the abstract module declares no predicate " + prefix + pre)
	}
	w := byName[prefix+witness]
	switch {
	case w == nil || w.kind != kwLemma:
		report("the abstract module declares no lemma " + prefix + witness)
	case w.params || len(w.requires) != 0:
		report(prefix + witness + " has no parameters and no requires clause")
	case len(w.ensures) != 1 || !isSingleCall(w.ensures[0], pre):
		report(fmt.Sprintf("the one ensures clause of %s is a single call of %s", prefix+witness, pre))
	case !w.hasBody:
		report(prefix + witness + " has a body: without one it is an axiom")
	}
	return problems
}

// witnessNames returns the qualified witness lemma of each method within the abstract module.
func (c *component) witnessNames() []string {
	var names []string
	for _, m := range c.contractModules() {
		for _, d := range m.decls {
			if d.kind == kwMethod {
				names = append(names, m.path+separator+d.local()+witnessSuffix)
			}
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
