package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
	"github.com/dostark/exaix-go/internal/schemas"
)

// daemonPlanSkills loads the selected skill files into a planning context.
type daemonPlanSkills struct {
	source *platform.SkillSource
}

// LoadSkills returns the pinned or trigger-matched skills and their sidecar tools.
func (r daemonPlanSkills) LoadSkills(
	ctx context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	if len(req.Requested) > 0 {
		selected := l0.MergePlanningSkills(req.Requested, nil, req.Defaults, nil)
		if len(selected) == 0 {
			return daemon.SkillLoadResult{}, nil
		}
		matched := &l0.SkillsContext{Matched: make([]l0.SkillMatch, 0, len(selected))}
		for _, name := range selected {
			entry, found, err := r.loadPinnedSkill(ctx, name)
			if err != nil {
				return daemon.SkillLoadResult{}, err
			}
			if found {
				matched.Matched = append(matched.Matched, entry)
			}
		}
		matched.TotalAvailable = int64(len(matched.Matched))
		return daemon.SkillLoadResult{Skills: matched}, nil
	}
	return r.loadMatchedSkills(ctx, req)
}

func (r daemonPlanSkills) loadPinnedSkill(
	ctx context.Context, name string,
) (l0.SkillMatch, bool, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillFileName)
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok && readErr.Kind == platform.FileReadMissing {
		return l0.SkillMatch{}, false, nil
	}
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	sidecar, hasSidecar, err := r.skillSidecar(ctx, name)
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	critical := hasSidecar && sidecar.Critical.IsSet() && sidecar.Critical.Value
	return l0.SkillMatch{
		SkillID: name, Name: name, Description: frontmatter.Description, Content: string(raw), Critical: critical,
		SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
	}, true, nil
}

func (r daemonPlanSkills) loadMatchedSkills(
	ctx context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	names, err := r.source.ListSkills(ctx)
	if err != nil {
		return daemon.SkillLoadResult{}, err
	}
	slices.Sort(names)
	catalog := make([]l0.SkillTriggerEntry, 0, len(names))
	byName := make(map[string]l0.SkillMatch, len(names))
	sidecarTools := make(map[string][]string, len(names))
	for _, name := range names {
		entry, tools, loadErr := r.catalogEntry(ctx, name, req.Settings)
		if loadErr != nil {
			return daemon.SkillLoadResult{}, loadErr
		}
		catalog = append(catalog, entry)
		byName[name] = entry.Skill
		sidecarTools[name] = tools
	}
	result := l0.MatchSkills(catalog, req.Match, req.Settings)
	matchedByName := make(map[string]l0.SkillMatch, len(result.Matched))
	matchedIDs := make([]string, 0, len(result.Matched))
	for _, match := range result.Matched {
		matchedByName[match.SkillID] = match
		matchedIDs = append(matchedIDs, match.SkillID)
	}
	skills, err := r.selectMatchedSkills(ctx, req, matchedIDs, matchedByName, byName)
	if err != nil {
		return daemon.SkillLoadResult{}, err
	}
	matchedTools := matchedSkillTools(result.Matched, sidecarTools)
	return daemon.SkillLoadResult{Skills: skills, Match: &result, MatchedTools: matchedTools}, nil
}

func (r daemonPlanSkills) selectMatchedSkills(
	ctx context.Context,
	req daemon.SkillLoadRequest,
	matchedIDs []string,
	matchedByName map[string]l0.SkillMatch,
	byName map[string]l0.SkillMatch,
) (*l0.SkillsContext, error) {
	selected := l0.MergePlanningSkills(req.Requested, matchedIDs, req.Defaults, nil)
	if len(selected) == 0 {
		//nolint:nilnil // no selected skills is a valid empty result.
		return nil, nil
	}
	skillsContext := &l0.SkillsContext{Matched: make([]l0.SkillMatch, 0, len(selected))}
	for _, name := range selected {
		if matched, ok := matchedByName[name]; ok {
			skillsContext.Matched = append(skillsContext.Matched, matched)
			continue
		}
		if loaded, ok := byName[name]; ok {
			skillsContext.Matched = append(skillsContext.Matched, loaded)
			continue
		}
		pinned, found, loadErr := r.loadPinnedSkill(ctx, name)
		if loadErr != nil {
			return nil, loadErr
		}
		if found {
			skillsContext.Matched = append(skillsContext.Matched, pinned)
		}
	}
	skillsContext.TotalAvailable = int64(len(skillsContext.Matched))
	return skillsContext, nil
}

func matchedSkillTools(
	matched []l0.SkillMatch, sidecarTools map[string][]string,
) [][]string {
	matchedTools := make([][]string, 0, len(matched))
	for _, match := range matched {
		tools := slices.Clone(sidecarTools[match.SkillID])
		if tools == nil {
			tools = []string{}
		}
		matchedTools = append(matchedTools, tools)
	}
	return matchedTools
}

func (r daemonPlanSkills) catalogEntry(
	ctx context.Context, name string, settings schemas.SkillsConfig,
) (l0.SkillTriggerEntry, []string, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillFileName)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	sidecar, hasSidecar, err := r.skillSidecar(ctx, name)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	var triggers schemas.SkillTriggers
	source := schemas.SkillTriggersSourceDescription
	if hasSidecar && sidecar.Triggers.IsSet() {
		triggers = sidecar.Triggers.Value
		source = schemas.SkillTriggersSourceAuthored
	} else {
		triggers.Keywords = schemas.Set(l0.FallbackSkillKeywords(name, frontmatter.Description, settings))
	}
	tools := sidecarSkillTools(sidecar, hasSidecar)
	title := name
	if hasSidecar && sidecar.Title.IsSet() {
		title = sidecar.Title.Value
	}
	critical := hasSidecar && sidecar.Critical.IsSet() && sidecar.Critical.Value
	var tags []string
	if triggers.Tags.IsSet() {
		tags = slices.Clone(triggers.Tags.Value)
	}
	skill := l0.SkillMatch{
		SkillID: name, Name: title, Description: frontmatter.Description,
		Content: skillBody(raw), Critical: critical, Tags: tags,
		SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
	}
	return l0.SkillTriggerEntry{
		Name: name, Triggers: triggers, Tools: tools, Source: source, Skill: skill,
	}, tools, nil
}

func sidecarSkillTools(sidecar schemas.SkillSidecar, hasSidecar bool) []string {
	if !hasSidecar || !sidecar.Tools.IsSet() || len(sidecar.Tools.Value) == 0 {
		return nil
	}
	out := make([]string, 0, len(sidecar.Tools.Value))
	for _, name := range sidecar.Tools.Value {
		out = append(out, string(name))
	}
	return out
}

// skillSidecar reads the optional exaix.yaml sidecar. A missing sidecar is absent; an invalid sidecar is an error.
func (r daemonPlanSkills) skillSidecar(
	ctx context.Context, name string,
) (schemas.SkillSidecar, bool, error) {
	sidecar, _, err := readOptionalSkillSidecar(ctx, r.source, name)
	if err != nil || sidecar == nil {
		return schemas.SkillSidecar{}, false, err
	}
	return *sidecar, true, nil
}

func skillBody(raw []byte) string {
	text := string(raw)
	if !strings.HasPrefix(text, "---\n") {
		return text
	}
	_, body, found := strings.Cut(text[len("---\n"):], "\n---\n")
	if !found {
		return text
	}
	return strings.TrimSpace(body)
}

// planningPromptSettings resolves the prompt-budget policy of the startup config and the planning tokenizer.
// A config without [budget_enforcement] keeps the kept defaults: enforcement on for cloud and local models.
func planningPromptSettings(cfg schemas.Config) (l0.PromptBudgetPolicy, l0.Tokenizer) {
	effective := l1.ResolveEffectiveBudgetPolicy(cfg)
	policy := l0.PromptBudgetPolicy{Cloud: effective.Cloud, Local: effective.Local}
	if effective.Enabled.IsSet() {
		enabled := effective.Enabled.Value
		policy.Enabled = &enabled
	}
	if effective.CostTargetTokens.IsSet() {
		target := int64(effective.CostTargetTokens.Value)
		policy.CostTargetTokens = &target
	}
	return policy, tokenizer.NewO200k()
}

// daemonRequestFiles reads watched requests and publishes plan views below four scoped roots.
type daemonRequestFiles struct {
	requestsRoot *os.Root
	plansRoot    *os.Root
	activeRoot   *os.Root
	archiveRoot  *os.Root
}

// planningOpenedRoot is one opened view root with its cleaned configured path key and directory identity.
type planningOpenedRoot struct {
	root *os.Root
	key  string
	info os.FileInfo
}

// openPlanningRoot opens one view directory below the workspace and records its cleaned key and identity.
func openPlanningRoot(root, workspace, dir string) (planningOpenedRoot, error) {
	opened, key, err := platform.OpenLocalDir(root, workspace, dir)
	if err != nil {
		return planningOpenedRoot{}, err
	}
	info, err := opened.Stat(".")
	if err != nil {
		_ = opened.Close()
		return planningOpenedRoot{}, platform.ErrWatchPathUnsafe
	}
	return planningOpenedRoot{root: opened, key: key, info: info}, nil
}

func openPlanningFiles(root string, startup l1.StartupConfig) (daemonRequestFiles, error) {
	var files daemonRequestFiles
	paths := startup.Config.Paths
	requests, err := openPlanningRoot(root, paths.Workspace, paths.Requests)
	if err != nil {
		return daemonRequestFiles{}, err
	}
	files.requestsRoot = requests.root
	plans, err := openPlanningRoot(root, paths.Workspace, paths.Plans)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.plansRoot = plans.root
	active, err := openPlanningRoot(root, paths.Workspace, paths.Active)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.activeRoot = active.root
	archive, err := openPlanningRoot(root, paths.Workspace, paths.Archive)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.archiveRoot = archive.root
	if !planningRootsAllowed(requests, plans, active, archive) {
		files.Close()
		return daemonRequestFiles{}, platform.ErrWatchPathUnsafe
	}
	return files, nil
}

// planningRootsAllowed accepts only the supported Plans/Active shared directory overlap.
func planningRootsAllowed(requests, plans, active, archive planningOpenedRoot) bool {
	return !planningRootsOverlap(requests, plans) &&
		!planningRootsOverlap(requests, active) &&
		!planningRootsOverlap(requests, archive) &&
		!planningRootsOverlap(archive, plans) &&
		!planningRootsOverlap(archive, active) &&
		(!planningRootsOverlap(plans, active) || planningRootsSame(plans, active))
}

// planningRootsOverlap reports whether two roots share or nest under one path or name one directory.
func planningRootsOverlap(first, second planningOpenedRoot) bool {
	if planningRootsSame(first, second) {
		return true
	}
	return planningPathContains(first.key, second.key) || planningPathContains(second.key, first.key)
}

// planningRootsSame reports whether two roots name one directory by key or device and inode.
func planningRootsSame(first, second planningOpenedRoot) bool {
	return first.key == second.key || os.SameFile(first.info, second.info)
}

// planningPathContains reports whether parent equals child or one of child's path ancestors.
func planningPathContains(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+"/")
}

// Close releases every opened root. It is safe on a zero value and on a repeated call.
func (f daemonRequestFiles) Close() {
	for _, root := range []*os.Root{f.requestsRoot, f.plansRoot, f.activeRoot, f.archiveRoot} {
		if root != nil {
			_ = root.Close()
		}
	}
}

// ReadRequestFile reads one watched request file below the request root.
func (f daemonRequestFiles) ReadRequestFile(ctx context.Context, name string) ([]byte, error) {
	data, err := platform.ReadBoundedRequestFile(ctx, f.requestsRoot, name, planningRequestLimit)
	var readErr *platform.FileReadError
	if errors.As(err, &readErr) &&
		(readErr.Kind == platform.FileReadSymlink || readErr.Kind == platform.FileReadNotRegular) {
		return nil, daemon.ErrRequestSymlink
	}
	return data, err
}

// ReplaceRequestFile replaces one held request file when its digest still equals expected.
func (f daemonRequestFiles) ReplaceRequestFile(
	ctx context.Context, name string, data []byte, expected leaf.Digest,
) error {
	err := platform.ReplaceRequestFile(ctx, f.requestsRoot, name, data, expected)
	switch {
	case errors.Is(err, platform.ErrRequestChanged):
		return daemon.ErrRequestFileChanged
	case errors.Is(err, platform.ErrRequestWriteFailed):
		return daemon.ErrRequestWriteFailed
	default:
		return err
	}
}

// ListRequestFiles returns the regular Markdown files below the request root.
func (f daemonRequestFiles) ListRequestFiles(_ context.Context) ([]string, error) {
	dir, err := f.requestsRoot.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), requestMarkdownSuffix) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// WritePlanView writes the rendered view atomically below the plans root.
func (f daemonRequestFiles) WritePlanView(_ context.Context, filename string, data []byte) error {
	temp, err := writePlanViewTemp(f.plansRoot, data)
	if err != nil {
		return err
	}
	if err = f.plansRoot.Rename(temp, filename); err != nil {
		_ = f.plansRoot.Remove(temp)
		return err
	}
	return nil
}

// writePlanViewTemp writes data to a new synced temporary file in root and returns its name.
func writePlanViewTemp(root *os.Root, data []byte) (string, error) {
	temp, err := planningTempName()
	if err != nil {
		return "", err
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, planningViewMode)
	if err != nil {
		return "", err
	}
	writeErr := planningWriteAndSync(file, data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(temp)
		return "", errors.New("plan view write failed")
	}
	return temp, nil
}

func planningTempName() (string, error) {
	raw := make([]byte, planningViewTempByte)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return planningViewTemp + hex.EncodeToString(raw), nil
}

func planningWriteAndSync(file *os.File, data []byte) error {
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}
