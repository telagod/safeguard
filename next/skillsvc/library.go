// Package skillsvc manages the writable skill library for safeguard-next.
// Built-in skills ship in /opt/next-skills-builtin and are merged into a persistent
// library directory (under DATA_DIR) on startup so operator edits/uploads survive
// image upgrades without losing custom skills.
package skillsvc

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	disabledMarker = ".disabled"
	manifestName   = ".builtin-manifest.json"
)

// SkillGroup maps a skill name to a human-friendly Chinese category group.
var SkillGroup = map[string]string{
	"api-recon": "侦察测绘", "bbot-recon": "侦察测绘", "scopesentry": "侦察测绘", "api-security": "侦察测绘",
	"nuclei-scan": "CVE 深度作战", "cve-chain-exploit": "CVE 深度作战", "playwright-cli": "自动化扫描", "browser-exploitation": "漏洞利用",
	"codeaudit": "代码审计", "code-informed-pentest": "代码审计", "third-party-code-review": "代码审计", "patch-diff": "代码审计",
	"gsc-sast": "代码审计", "ghidra": "逆向工程", "edr-bypass-re": "逆向工程", "rea": "逆向工程",
	"ai-app-security": "新兴技术栈", "ai-key-valuation": "新兴技术栈", "ci-cd-supply-chain": "云与基础设施",
	"cloud-security": "云与基础设施", "kubernetes-container": "云与基础设施", "iot-protocols": "移动与物联网",
	"mobile-security": "移动与物联网", "mqtt-iov": "移动与物联网", "satcom-recon": "移动与物联网",
	"active-directory": "内网与域渗透", "c2-pivoting": "内网与域渗透", "lateral-movement": "内网与域渗透",
	"post-exploit-getshell": "后渗透与利用", "deep-penetration": "后渗透与利用", "exploit-dev": "漏洞利用",
	"business-logic-exploit": "漏洞利用", "artex-auth-rce": "漏洞利用", "chain-and-scripting": "漏洞利用",
	"api-bola": "漏洞利用", "credential-triage": "凭据与证据", "finding-evidence": "凭据与证据",
	"web-recon": "侦察测绘", "deep-security": "综合方法论",
}

type Summary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Group       string `json:"group"`
	Enabled     bool   `json:"enabled"`
	Origin      string `json:"origin"` // builtin | custom | modified
	SizeBytes   int64  `json:"size_bytes"`
	FileCount   int    `json:"file_count"`
}

type Library struct {
	Dir        string // persistent library directory
	BuiltinDir string // read-only builtin template directory (optional)
}

func New(dir, builtinDir string) *Library {
	return &Library{Dir: dir, BuiltinDir: builtinDir}
}

type manifest map[string]map[string]string // skill -> (relpath -> sha256)

func hashBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func skillDirSHA(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = hashBytes(data)
		return nil
	})
	return out
}

func loadManifest(dir string) manifest {
	m := manifest{}
	data, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err == nil {
		_ = json.Unmarshal(data, &m)
	}
	if m == nil {
		m = manifest{}
	}
	return m
}

func saveManifest(dir string, m manifest) {
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, manifestName), b, 0o644)
}

// Init merges builtin skills into the persistent library and returns nil on first create.
func (l *Library) Init() error {
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return err
	}
	_ = os.Chmod(l.Dir, 0o755)
	lm := loadManifest(l.Dir)
	if l.BuiltinDir == "" {
		return nil
	}
	bmHashes := map[string]map[string]string{}
	entries, err := os.ReadDir(l.BuiltinDir)
	if err != nil {
		return nil // builtin dir missing is non-fatal
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		if !ValidSkillName(name) {
			continue
		}
		src := filepath.Join(l.BuiltinDir, name)
		dst := filepath.Join(l.Dir, name)
		bmHashes[name] = computeAdaptedDirHashes(src)
		_, statErr := os.Stat(dst)
		if os.IsNotExist(statErr) {
			// Brand new builtin skill in this release.
			if err := copyDirTree(src, dst, true); err != nil {
				continue
			}
			_ = os.WriteFile(filepath.Join(dst, ".from-builtin"), []byte("1"), 0o644)
		} else if lastLocal, tracked := lm[name]; (tracked && lastLocal != nil && sameHashes(lastLocal, skillDirSHA(dst))) || legacyUntouchedBuiltin(dst, src) {
			// Local skill is still in our last-synced state (or untouched legacy import):
			// safe to refresh from builtin while preserving .disabled.
			_, disErr := os.Stat(filepath.Join(dst, disabledMarker))
			disabled := disErr == nil
			_ = os.RemoveAll(dst)
			if err := copyDirTree(src, dst, true); err != nil {
				continue
			}
			if disabled {
				_ = os.WriteFile(filepath.Join(dst, disabledMarker), []byte("1"), 0o644)
			}
			_ = os.WriteFile(filepath.Join(dst, ".from-builtin"), []byte("1"), 0o644)
		}
		// Otherwise operator customized this skill locally: never overwrite whole file,
		// but refresh the sandbox runtime banner block so new bridged tools are advertised.
		if mdBytes, err := os.ReadFile(filepath.Join(dst, "SKILL.md")); err == nil {
			up := RefreshBanner(mdBytes)
			if !bytes.Equal(up, mdBytes) {
				_ = os.WriteFile(filepath.Join(dst, "SKILL.md"), up, 0o644)
			}
		}
	}
	// Also refresh banners for first-time imported builtin dirs.
	for _, e := range entries {
		if !e.IsDir() || !ValidSkillName(e.Name()) {
			continue
		}
		p := filepath.Join(l.Dir, e.Name(), "SKILL.md")
		if mdBytes, err := os.ReadFile(p); err == nil {
			if up := RefreshBanner(mdBytes); !bytes.Equal(up, mdBytes) {
				_ = os.WriteFile(p, up, 0o644)
			}
		}
	}
	// Record current adapted local hashes for future upgrade comparison.
	nb := manifest{}
	for name := range bmHashes {
		nb[name] = skillDirSHA(filepath.Join(l.Dir, name))
	}
	saveManifest(l.Dir, nb)
	return nil
}

func computeAdaptedDirHashes(src string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if strings.EqualFold(filepath.Base(rel), "SKILL.md") {
			data = AdaptMainSkill(data, filepath.Base(src))
		}
		out[filepath.ToSlash(rel)] = hashBytes(data)
		return nil
	})
	return out
}

// legacyUntouchedBuiltin recognizes directories synced by older versions whose
// manifest was always empty (so tracked==false). Only matches dirs carrying the
// .from-builtin marker, no unexpected files, and SKILL.md still carrying the legacy banner.
func legacyUntouchedBuiltin(dst, src string) bool {
	if _, err := os.Stat(filepath.Join(dst, ".from-builtin")); err != nil {
		return false
	}
	allowed := map[string]bool{}
	_ = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if rel, rerr := filepath.Rel(src, p); rerr == nil {
				allowed[filepath.ToSlash(rel)] = true
			}
		}
		return nil
	})
	for k := range skillDirSHA(dst) {
		if strings.HasPrefix(k, ".") {
			continue
		}
		if !allowed[k] {
			return false
		}
	}
	md, err := os.ReadFile(filepath.Join(dst, "SKILL.md"))
	if err != nil {
		return false
	}
	return strings.Contains(string(md), "本指南源自 main 平台的")
}

func sameHashes(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func copyDirTree(src, dst string, sanitize bool) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	_ = os.Chmod(dst, 0o755)
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil || rel == "." {
			return nil
		}
		// Never follow symlinks.
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			return os.Chmod(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if sanitize && strings.EqualFold(filepath.Base(rel), "SKILL.md") {
			data = AdaptMainSkill(data, filepath.Base(src))
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
		return os.Chmod(target, 0o644)
	})
}

func ValidSkillName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	if name[0] == '-' || name[len(name)-1] == '-' || strings.Contains(name, "--") {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
			return false
		}
	}
	return true
}

// ParseFrontmatter extracts simple YAML frontmatter fields name/description.
func ParseFrontmatter(data []byte) (name, desc string, body string) {
	s := string(data)
	if !strings.HasPrefix(s, "---") {
		return "", "", s
	}
	rest := strings.TrimLeft(strings.TrimPrefix(s, "---"), "\r\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", "", s
	}
	fm := rest[:idx]
	body = strings.TrimLeft(rest[idx+4:], "\r\n")
	for _, line := range strings.Split(fm, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "name:") {
			name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), `"'`)
		} else if strings.HasPrefix(line, "description:") {
			desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), `"'`)
		}
	}
	return name, desc, body
}

func skillRelPath(rel string) (string, error) {
	rel = strings.TrimSpace(strings.TrimPrefix(rel, "/"))
	if rel == "" {
		return "", errors.New("empty path")
	}
	if strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return "", errors.New("illegal path")
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("invalid path segment %q", part)
		}
	}
	return rel, nil
}

func (l *Library) resolve(name, rel string) (string, error) {
	if !ValidSkillName(name) {
		return "", errors.New("invalid skill name")
	}
	base := filepath.Join(l.Dir, name)
	if rel == "" {
		return base, nil
	}
	cleanRel, err := skillRelPath(rel)
	if err != nil {
		return "", err
	}
	full := filepath.Join(base, cleanRel)
	relCheck, err := filepath.Rel(base, full)
	if err != nil || strings.HasPrefix(relCheck, "..") {
		return "", errors.New("path escapes skill root")
	}
	// Reject symlink components.
	cur := base
	for _, part := range strings.Split(cleanRel, "/") {
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symlink not allowed")
		}
	}
	return full, nil
}

func (l *Library) List() ([]Summary, error) {
	entries, err := os.ReadDir(l.Dir)
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || !ValidSkillName(e.Name()) {
			continue
		}
		name := e.Name()
		dir := filepath.Join(l.Dir, name)
		sum := Summary{Name: name, Group: groupFor(name), Origin: "custom"}
		if _, err := os.Stat(filepath.Join(dir, ".from-builtin")); err == nil {
			sum.Origin = "builtin"
		}
		_, disErr := os.Stat(filepath.Join(dir, disabledMarker))
		sum.Enabled = disErr != nil
		mdPath := filepath.Join(dir, "SKILL.md")
		if data, err := os.ReadFile(mdPath); err == nil {
			_, desc, _ := ParseFrontmatter(data)
			sum.Description = desc
		}
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			bn := filepath.Base(p)
			if bn == disabledMarker || bn == ".from-builtin" {
				return nil
			}
			if fi, err := d.Info(); err == nil {
				sum.SizeBytes += fi.Size()
			}
			sum.FileCount++
			return nil
		})
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func groupFor(name string) string {
	if g, ok := SkillGroup[name]; ok {
		return g
	}
	return "自定义 Skill"
}

func (l *Library) SetEnabled(name string, enabled bool) error {
	dir, err := l.resolve(name, "")
	if err != nil {
		return err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return errors.New("skill not found")
	}
	marker := filepath.Join(dir, disabledMarker)
	if enabled {
		if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(marker, []byte("1"), 0o644)
}

func (l *Library) Files(name string) ([]string, error) {
	dir, err := l.resolve(name, "")
	if err != nil {
		return nil, err
	}
	var out []string
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == disabledMarker {
			return nil
		}
		if d.IsDir() {
			out = append(out, rel+"/")
		} else {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func (l *Library) ReadFile(name, rel string) (string, error) {
	p, err := l.resolve(name, rel)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", errors.New("file not found")
	}
	if len(data) > 1024*1024 {
		return "", errors.New("file too large to edit (max 1MB)")
	}
	return string(data), nil
}

func (l *Library) WriteFile(name, rel string, content []byte) error {
	p, err := l.resolve(name, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	_ = os.Chmod(filepath.Dir(p), 0o755)
	return os.WriteFile(p, content, 0o644)
}

func (l *Library) CreateDir(name, rel string) error {
	p, err := l.resolve(name, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return err
	}
	return os.Chmod(p, 0o755)
}

func (l *Library) Create(name, description, instructions string) error {
	name = strings.TrimSpace(name)
	if !ValidSkillName(name) {
		return errors.New("skill name must be 1-64 lowercase letters, digits, hyphens (no leading/trailing/double hyphen)")
	}
	if strings.TrimSpace(description) == "" {
		return errors.New("description is required")
	}
	dir := filepath.Join(l.Dir, name)
	if _, err := os.Stat(dir); err == nil {
		return errors.New("skill already exists")
	}
	if strings.TrimSpace(instructions) == "" {
		instructions = "# " + name + "\n\n## When to use\n\nDescribe when to invoke this playbook.\n\n## Procedure\n\n1. Step one…\n"
	}
	if strings.Contains(description, "\n") {
		description = strings.ReplaceAll(description, "\n", " ")
	}
	doc := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", name, description, strings.TrimLeft(instructions, "\n"))
	if err := l.WriteFile(name, "SKILL.md", []byte(doc)); err != nil {
		return err
	}
	return nil
}

func (l *Library) UpdateMeta(name, description string) error {
	data, err := l.ReadFile(name, "SKILL.md")
	if err != nil {
		return err
	}
	_, _, body := ParseFrontmatter([]byte(data))
	if strings.Contains(description, "\n") {
		description = strings.ReplaceAll(description, "\n", " ")
	}
	doc := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", name, description, body)
	return l.WriteFile(name, "SKILL.md", []byte(doc))
}

func (l *Library) DeleteSkill(name string) error {
	if !ValidSkillName(name) {
		return errors.New("invalid skill name")
	}
	dir := filepath.Join(l.Dir, name)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return errors.New("skill not found")
	}
	return os.RemoveAll(dir)
}

func (l *Library) DeletePath(name, rel string) error {
	p, err := l.resolve(name, rel)
	if err != nil {
		return err
	}
	if filepath.Base(p) == "SKILL.md" {
		return errors.New("SKILL.md cannot be deleted (delete the skill instead)")
	}
	return os.RemoveAll(p)
}

func decodeZipName(f *zip.File) string {
	if utf8.ValidString(f.Name) {
		return f.Name
	}
	// Legacy GBK-encoded zip filenames: best-effort decode via common byte mapping.
	// Main repo uses GBK; import simplified fallback: keep raw bytes trimmed.
	return strings.TrimRight(f.Name, "\x00")
}

func (l *Library) UploadZip(data []byte, overwrite bool) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("invalid zip: %w", err)
	}
	// Find SKILL.md root and top-level folder name.
	rootPrefix := ""
	fallbackName := ""
	for _, f := range zr.File {
		n := strings.TrimPrefix(filepath.ToSlash(decodeZipName(f)), "./")
		if strings.EqualFold(filepath.Base(n), "SKILL.md") {
			dirPart := filepath.ToSlash(filepath.Dir(n))
			if dirPart == "." {
				rootPrefix = ""
			} else {
				rootPrefix = strings.TrimSuffix(dirPart, "/") + "/"
				fallbackName = filepath.Base(filepath.Dir(n))
			}
			break
		}
	}
	if fallbackName == "" {
		return "", errors.New("zip must contain a SKILL.md")
	}
	// Validate all entries stay within rootPrefix (or extract relative to SKILL.md dir).
	var skillMD []byte
	targetName := ""
	for _, f := range zr.File {
		rawName := strings.TrimPrefix(filepath.ToSlash(decodeZipName(f)), "./")
		rel := strings.TrimPrefix(rawName, rootPrefix)
		if rel == rawName && rootPrefix != "" {
			continue // file outside skill root folder
		}
		if rel == "" || f.FileInfo().IsDir() {
			continue
		}
		if strings.EqualFold(rel, "SKILL.md") {
			b, err := readZipEntry(f, 4*1024*1024)
			if err != nil {
				return "", err
			}
			skillMD = b
			// Prefer frontmatter name if valid; else folder name.
			fmName, _, _ := ParseFrontmatter(skillMD)
			if ValidSkillName(fmName) {
				targetName = fmName
			} else if ValidSkillName(fallbackName) {
				targetName = fallbackName
			}
			// Sanitize skill name if Chinese/etc.: derive from description or slug.
			if targetName == "" {
				targetName = sanitizeASCIIStem(fallbackName)
			}
			break
		}
	}
	if skillMD == nil || targetName == "" {
		return "", errors.New("no valid SKILL.md found in zip")
	}
	if !ValidSkillName(targetName) {
		targetName = "skill-" + hashBytes(skillMD)[:8]
	}
	dst := filepath.Join(l.Dir, targetName)
	if _, err := os.Stat(dst); err == nil && !overwrite {
		return "", fmt.Errorf("skill %q already exists (enable overwrite to replace)", targetName)
	}
	if overwrite {
		_ = os.RemoveAll(dst)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return "", err
	}
	count := 0
	for _, f := range zr.File {
		rawName := strings.TrimPrefix(filepath.ToSlash(decodeZipName(f)), "./")
		rel := strings.TrimPrefix(rawName, rootPrefix)
		if rel == "" || f.FileInfo().IsDir() {
			continue
		}
		// Security: reject path traversal in entry name.
		if strings.Contains(rawName, "..") && !strings.HasPrefix(rel, ".") {
			// rel already stripped rootPrefix; still validate with skillRelPath
		}
		if _, err := skillRelPath(rel); err != nil {
			continue
		}
		if strings.HasPrefix(rel, "__MACOSX/") || strings.Contains(rel, "/__MACOSX/") {
			continue
		}
		b, err := readZipEntry(f, 8*1024*1024)
		if err != nil {
			continue
		}
		if err := l.WriteFile(targetName, rel, b); err != nil {
			return "", err
		}
		count++
	}
	if count == 0 {
		return "", errors.New("zip contained no files")
	}
	return targetName, nil
}

func readZipEntry(f *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	lr := io.LimitReader(rc, maxBytes+1)
	b, err := io.ReadAll(lr)
	if int64(len(b)) > maxBytes {
		return nil, errors.New("zip entry too large")
	}
	return b, err
}

func sanitizeASCIIStem(in string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(in) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) < 2 {
		s = "custom-" + s
	}
	if len(s) > 48 {
		s = s[:48]
	}
	return strings.TrimRight(s, "-")
}

// ListEnabledSummaries lists enabled skills from a directory without needing a Library struct.
func ListEnabledSummaries(dir string) ([]Summary, error) {
	l := &Library{Dir: dir}
	items, err := l.List()
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(items))
	for _, it := range items {
		if it.Enabled {
			out = append(out, it)
		}
	}
	return out, nil
}
