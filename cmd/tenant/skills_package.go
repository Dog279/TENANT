package main

// skills_package.go imports and exports skills as Agent Skills packages
// (SKILL.md, TEN-298; the format is internal/skillpkg). An imported skill is
// untrusted until the operator trusts it, and nothing in a package grants
// anything: allowed-tools become the skill's required tools, which decide only
// where it is offered (skillToolAvailable), never what is approved.
//
// The text files under a package's scripts/ are installed in the data dir
// (TEN-590), each with its sha256 on the skill. The OS plugin's skill_script
// runs one, for a trusted skill only, if it is still what was imported, as a
// command behind an approval asked every time (skillScripts).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"tenant/internal/fsperm"
	"tenant/internal/memory/skills"
	"tenant/internal/model"
	"tenant/internal/plugins/osys"
	"tenant/internal/skillpkg"
)

// Metadata keys Tenant writes into an exported package. Other tools ignore
// metadata they do not know, so the package opens anywhere (ADR 0001).
const (
	metaVersion = "version"       // the conventional key; read back on import
	metaOrigin  = "tenant-origin" // how the skill came to be where it was exported
)

// importedSkill reports what importSkillPackage did.
type importedSkill struct {
	Name      string
	Trusted   bool
	Unchanged bool     // the same package was already imported
	Scripts   []string // the scripts installed
	Files     []string // bundled files not installed, a skipped script with why
	Unknown   []string // frontmatter keys the specification does not define
	Requires  []string
}

// Summary is the one-paragraph report a surface prints.
func (r importedSkill) Summary() string {
	var b strings.Builder
	switch {
	case r.Unchanged && r.Trusted:
		fmt.Fprintf(&b, "skill %q is already imported and unchanged (trusted)", r.Name)
	case r.Unchanged:
		fmt.Fprintf(&b, "skill %q is already imported and unchanged (untrusted)", r.Name)
	case r.Trusted:
		fmt.Fprintf(&b, "imported skill %q, trusted", r.Name)
	default:
		fmt.Fprintf(&b, "imported skill %q, untrusted: it is not offered to the agent until you review it (/skills show %s) and trust it (/skills trust %s)", r.Name, r.Name, r.Name)
	}
	if len(r.Requires) > 0 {
		fmt.Fprintf(&b, "\n  expects tools: %s (offered only where they are enabled; this approves nothing)", strings.Join(r.Requires, ", "))
	}
	if len(r.Scripts) > 0 {
		fmt.Fprintf(&b, "\n  scripts installed (skill_script runs them for a trusted skill, each behind an approval): %s", strings.Join(r.Scripts, ", "))
	}
	if len(r.Files) > 0 {
		fmt.Fprintf(&b, "\n  not installed (Tenant keeps the instructions and the scripts only): %s", strings.Join(r.Files, ", "))
	}
	if len(r.Unknown) > 0 {
		fmt.Fprintf(&b, "\n  ignored frontmatter: %s", strings.Join(r.Unknown, ", "))
	}
	return b.String()
}

// importSkillPackage stores the package at path (its directory or SKILL.md)
// as agentID's skill, and installs its scripts under dataDir. It is untrusted
// unless trust is set. A package may replace a skill it imported before, never
// one made another way; one whose instructions or scripts changed comes back
// untrusted.
func importSkillPackage(ctx context.Context, st *skills.Store, emb model.Embedder, dataDir, agentID, path string, trust bool) (importedSkill, error) {
	p, err := skillpkg.Read(path)
	if err != nil {
		return importedSkill{}, err
	}
	if err := p.Validate(); err != nil {
		return importedSkill{}, fmt.Errorf("%s is not a valid Agent Skills package: %w", path, err)
	}
	scripts, skipped, err := p.ReadScripts()
	if err != nil {
		return importedSkill{}, fmt.Errorf("%s: %w", path, err)
	}
	info := &skills.PackageInfo{
		Source: p.Dir, Digest: p.Digest, License: p.License, Compatibility: p.Compatibility,
		Metadata: p.Metadata, Files: p.Files, ImportedAt: time.Now().UTC(),
	}
	for _, sc := range scripts {
		sum := sha256.Sum256(sc.Body)
		info.Scripts = append(info.Scripts, skills.Script{Path: sc.Path, SHA256: hex.EncodeToString(sum[:])})
	}
	res := importedSkill{Name: p.Name, Unknown: p.UnknownKeys, Requires: p.AllowedTools,
		Files: append(slices.DeleteFunc(info.NotInstalled(), func(f string) bool { return strings.HasPrefix(f, skillpkg.ScriptsDir) }), skipped...)}
	for _, sc := range info.Scripts {
		res.Scripts = append(res.Scripts, sc.Path)
	}

	cur, err := st.GetByName(ctx, agentID, p.Name)
	if err != nil {
		return res, err
	}
	live := cur != nil && cur.Status != skills.StatusTombstoned
	if live && cur.Origin != skills.OriginImport {
		return res, fmt.Errorf("a skill named %q already exists and was not imported: forget or rename it first", p.Name)
	}
	// Before the store: a store that fails afterwards leaves scripts whose
	// sums the skill does not hold, which skill_script refuses.
	if err := installSkillScripts(dataDir, agentID, p.Name, scripts); err != nil {
		return res, fmt.Errorf("install the scripts of %q: %w", p.Name, err)
	}
	if live && cur.Package != nil && cur.Package.Digest == p.Digest && slices.Equal(cur.Package.Scripts, info.Scripts) {
		return reimportUnchanged(ctx, st, agentID, p, cur, trust, res)
	}

	requires := append([]string{}, p.AllowedTools...) // non-nil: a re-import replaces the list
	sk := &skills.Skill{
		AgentID: agentID, Name: p.Name, Description: p.Description, Recipe: p.Body,
		Status: skills.StatusLive, Enabled: true,
		Trust: skills.TrustUntrusted, Origin: skills.OriginImport, Version: p.Metadata[metaVersion],
		RequiresTools: requires, Package: info,
	}
	if trust {
		sk.Trust = skills.TrustTrusted
	}
	sk.Embedding = embedSkill(ctx, emb, sk.Name, sk.Description)
	if _, err := st.UpsertWithSource(ctx, sk, "import"); err != nil {
		return res, err
	}
	res.Trusted = trust
	skills.Imported.Log(ctx, "skill", p.Name, "from", p.Dir, "digest", p.Digest, "trusted", trust, "unchanged", false)
	return res, nil
}

// reimportUnchanged is an import of the package cur already holds: it changes
// nothing but the trust, when trust asks for it.
func reimportUnchanged(ctx context.Context, st *skills.Store, agentID string, p *skillpkg.Package, cur *skills.Skill, trust bool, res importedSkill) (importedSkill, error) {
	res.Unchanged = true
	if trust && cur.Trust != skills.TrustTrusted {
		if _, err := st.SetTrust(ctx, agentID, p.Name, skills.TrustTrusted); err != nil {
			return res, err
		}
	}
	res.Trusted = trust || cur.Trust == skills.TrustTrusted
	skills.Imported.Log(ctx, "skill", p.Name, "from", p.Dir, "digest", p.Digest, "trusted", res.Trusted, "unchanged", true)
	return res, nil
}

// skillScriptDir is where agentID's skill name keeps its scripts:
// <data>/skills/<agent>/<skill>-<8 hex>/, as in its package (scripts/…). The
// hex is the start of the name's sha256, so two names a file system folds
// into one (aς and aσ on APFS or NTFS) still get folders of their own, and a
// name Windows reserves (con, nul) is not a folder's whole name. A valid name
// has no separator or dot to escape with.
func skillScriptDir(dataDir, agentID, name string) (string, error) {
	switch {
	case dataDir == "":
		return "", errors.New("no data dir to keep skill scripts in")
	case !filepath.IsLocal(agentID) || filepath.Base(agentID) != agentID:
		return "", fmt.Errorf("agent %q cannot name a folder", agentID)
	case skillpkg.ValidName(name) != nil:
		return "", fmt.Errorf("skill %q cannot name a folder", name)
	}
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dataDir, "skills", agentID, name+"-"+hex.EncodeToString(sum[:4])), nil
}

// installSkillScripts replaces the scripts folder of agentID's skill name with
// scripts: written in a folder of its own beside it, which then takes its
// place. With no scripts the folder goes.
func installSkillScripts(dataDir, agentID, name string, scripts []skillpkg.Script) error {
	dir, err := skillScriptDir(dataDir, agentID, name)
	if err != nil {
		return err
	}
	if len(scripts) == 0 {
		return os.RemoveAll(dir)
	}
	if err := fsperm.MkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "."+name+".new-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }() // nothing left once renamed
	for _, sc := range scripts {
		if !filepath.IsLocal(filepath.FromSlash(sc.Path)) {
			return fmt.Errorf("%s is not a path inside the package", sc.Path)
		}
		file := filepath.Join(tmp, filepath.FromSlash(sc.Path))
		if err := fsperm.MkdirAll(filepath.Dir(file)); err != nil {
			return err
		}
		if err := fsperm.WriteFile(file, sc.Body); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}

// skillScripts is the OS plugin's source of skill scripts (osys.SkillScripts):
// the skills agentID imported, from the store, and their installed scripts.
type skillScripts struct {
	st      *skills.Store
	dataDir string
	agentID string
}

// SkillScript is script of skill, if the skill is live, enabled and trusted,
// and the script is one it imported, still as it was. A relay's turn gets
// none: its approval card is cut short before the script and its arguments.
func (s skillScripts) SkillScript(ctx context.Context, skill, script string) (osys.SkillScript, error) {
	if surface := execSurfaceFrom(ctx); slices.Contains([]string{surfaceDiscord, surfaceTelegram, surfaceIMessage}, surface) {
		return osys.SkillScript{}, fmt.Errorf("a skill's script does not run from %s: the approval card there is cut short, before the script and its arguments. Run it from the terminal app or the dashboard", surface)
	}
	sk, err := s.st.GetByName(ctx, s.agentID, skill)
	if err != nil {
		return osys.SkillScript{}, err
	}
	if err := skillMayRun(sk, skill); err != nil {
		return osys.SkillScript{}, err
	}
	i := slices.IndexFunc(sk.Package.Scripts, func(sc skills.Script) bool { return sc.Path == script })
	if i < 0 {
		var have []string
		for _, sc := range sk.Package.Scripts {
			have = append(have, sc.Path)
		}
		return osys.SkillScript{}, fmt.Errorf("skill %s has no script %q; its scripts: %s", skill, script, strings.Join(have, ", "))
	}
	body, err := installedScript(s.dataDir, s.agentID, sk, sk.Package.Scripts[i])
	if err != nil {
		return osys.SkillScript{}, err
	}
	p := sk.Package
	// The approval's first line: a control character in the folder's name
	// cannot start another.
	source := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, p.Source)
	trust := fmt.Sprintf("not vetted (there is no signed skill marketplace yet), trusted by the operator, imported from %s on %s",
		source, p.ImportedAt.UTC().Format("2006-01-02 15:04 UTC"))
	return osys.SkillScript{Body: string(body), Trust: trust}, nil
}

// installedScript is the installed copy of sc, a script of sk, if it is still
// what the import recorded.
func installedScript(dataDir, agentID string, sk *skills.Skill, sc skills.Script) ([]byte, error) {
	dir, err := skillScriptDir(dataDir, agentID, sk.Name)
	if err != nil {
		return nil, err
	}
	body, err := skillpkg.ReadScript(dir, sc.Path)
	if err != nil {
		return nil, fmt.Errorf("the script %s of skill %s cannot be read (%v): import the package again", sc.Path, sk.Name, err)
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != sc.SHA256 {
		return nil, fmt.Errorf("the script %s of skill %s changed since it was imported: import the package again, and review it before you trust it", sc.Path, sk.Name)
	}
	return body, nil
}

// scriptsAsImported reports the first installed script of sk that is no
// longer what its import recorded, or that cannot be read: trusting the skill
// would trust that copy, which nobody imported.
func scriptsAsImported(dataDir, agentID string, sk *skills.Skill) error {
	if sk == nil || sk.Package == nil {
		return nil
	}
	for _, sc := range sk.Package.Scripts {
		if _, err := installedScript(dataDir, agentID, sk, sc); err != nil {
			return err
		}
	}
	return nil
}

// skillMayRun says why the scripts of sk (named name) may not run, if they
// may not.
func skillMayRun(sk *skills.Skill, name string) error {
	switch {
	case sk == nil || sk.Status == skills.StatusTombstoned:
		return fmt.Errorf("there is no skill named %q", name)
	case sk.Status != skills.StatusLive:
		return fmt.Errorf("skill %s is %s, not live: its scripts do not run", name, sk.Status)
	case !sk.Enabled:
		return fmt.Errorf("skill %s is disabled: its scripts do not run", name)
	case sk.Trust != skills.TrustTrusted:
		return fmt.Errorf("skill %s is not trusted, so its scripts do not run: the operator reviews it (/skills show %s) and trusts it (/skills trust %s) first", name, name, name)
	case sk.Package == nil || len(sk.Package.Scripts) == 0:
		return fmt.Errorf("skill %s has no installed scripts (a skill imported before Tenant installed scripts needs importing again)", name)
	}
	return nil
}

// exportSkillPackage writes agentID's skill name as parent/<name>/SKILL.md and
// returns the directory. A name the format does not allow is exported under
// its slug. Trust is not written: it is the importing operator's decision.
func exportSkillPackage(ctx context.Context, st *skills.Store, agentID, name, parent string) (string, error) {
	sk, err := st.GetByName(ctx, agentID, name)
	if err != nil {
		return "", err
	}
	if sk == nil || sk.Status == skills.StatusTombstoned {
		return "", fmt.Errorf("no skill named %q", name)
	}
	pkgName := sk.Name
	if skillpkg.ValidName(pkgName) != nil {
		pkgName = skillpkg.Slug(sk.Name)
		if pkgName == "" {
			return "", fmt.Errorf("skill %q has no characters an Agent Skills name allows", sk.Name)
		}
	}
	p := &skillpkg.Package{
		Name: pkgName, Description: sk.Description, Body: sk.Recipe,
		AllowedTools: sk.RequiresTools, Metadata: map[string]string{},
	}
	if sk.Package != nil {
		p.License, p.Compatibility = sk.Package.License, sk.Package.Compatibility
		maps.Copy(p.Metadata, sk.Package.Metadata)
	}
	if sk.Version != "" {
		p.Metadata[metaVersion] = sk.Version
	}
	if sk.Origin != "" {
		p.Metadata[metaOrigin] = sk.Origin
	}
	if len(p.Metadata) == 0 {
		p.Metadata = nil
	}
	dir, err := p.Write(parent)
	if err == nil {
		skills.Exported.Log(ctx, "skill", sk.Name, "dir", dir)
	}
	return dir, err
}

// embedSkill embeds "name: description", the text retrieval compares a turn
// against; nil when there is no embedder or it fails (the skill then ranks
// last, and `tenant memory reembed` can fill it in).
func embedSkill(ctx context.Context, emb model.Embedder, name, description string) []float32 {
	if emb == nil {
		return nil
	}
	vecs, err := emb.Embed(ctx, []string{name + ": " + description})
	if err != nil || len(vecs) != 1 {
		return nil
	}
	return vecs[0]
}

// skillToolAliases maps the tool names Agent Skills packages list in
// allowed-tools (the names of the agents they were written for) to Tenant's.
// A name Tenant does not know stays as written and is never available.
var skillToolAliases = map[string][]string{
	"bash":       {"os_exec"},
	"shell":      {"os_exec"},
	"powershell": {"os_exec"},
	"read":       {"os_read_file"},
	"write":      {"os_write_file"},
	"edit":       {"os_edit_file"},
	"multiedit":  {"os_edit_file"},
	"ls":         {"os_list_dir"},
	"glob":       {"os_list_dir"},
	"webfetch":   {"web_read"},
	"websearch":  {"web_search"},
}

// skillToolAvailable reports whether a required tool (as a package lists it:
// "Bash(git:*)", "Read", or a Tenant tool name) is enabled in tools.
func skillToolAvailable(enabled map[string]bool, required string) bool {
	name := strings.TrimSpace(required)
	if i := strings.IndexByte(name, '('); i > 0 {
		name = name[:i]
	}
	if enabled[name] {
		return true
	}
	aliases, ok := skillToolAliases[strings.ToLower(name)]
	if !ok {
		return false
	}
	for _, a := range aliases {
		if enabled[a] {
			return true
		}
	}
	return false
}
