package runner

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"valluvapp/core"
)

// GenI18nOptions configures offline grid/OLAP i18n key extraction and syncing.
type GenI18nOptions struct {
	LocalesDir    string
	Strict        bool
	ExtraOLAPDirs []string
	NoPrune       bool
	CustomerOnly  bool
}

// GenI18nCommand extracts canonical OLTP + OLAP i18n keys offline and syncs UI grid.json catalogs.
type GenI18nCommand struct {
	localesDir   string
	strict       bool
	olapDirsRaw  string
	noPrune      bool
	customerOnly bool

	fs            *flag.FlagSet
	requiredFlags []string
	name          string
	description   string
}

func (c *GenI18nCommand) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)
	c.fs.StringVar(&c.localesDir, "locales", defaultLocalesDir, "Path to theapp locales root directory")
	c.fs.BoolVar(&c.strict, "strict", false, "Exit non-zero if any target locale grid.json has missing translations")
	c.fs.StringVar(&c.olapDirsRaw, "olap-dir", "", "Comma-separated directories of custom tenant olap_catalog*.json files")
	c.fs.BoolVar(&c.noPrune, "no-prune", false, "Preserve extra keys in grid.json that are absent from canonical schemas/catalogs")
	c.fs.BoolVar(&c.customerOnly, "customer", false, "Customer self-care mode: exclude internal/admin/OLAP keys and populate fallback labels")
	c.requiredFlags = []string{}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

func (c *GenI18nCommand) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	if err := VerifyArguments(ctx, c, args); err != nil {
		return err
	}
	if strings.TrimSpace(c.localesDir) == "" {
		c.localesDir = defaultLocalesDir
	}
	return nil
}

func (c *GenI18nCommand) Name() string        { return c.name }
func (c *GenI18nCommand) Description() string { return c.description }
func (c *GenI18nCommand) GetFlags() *flag.FlagSet {
	return c.fs
}
func (c *GenI18nCommand) GetRequiredFlags() []string { return c.requiredFlags }

func (c *GenI18nCommand) Run(ctx core.SystemContext, _ core.TenantConfig, _ []string) core.Err {
	var extraDirs []string
	for _, raw := range strings.Split(c.olapDirsRaw, ",") {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			extraDirs = append(extraDirs, trimmed)
		}
	}
	return RunGenI18nWithOptions(GenI18nOptions{
		LocalesDir:    c.localesDir,
		Strict:        c.strict,
		ExtraOLAPDirs: extraDirs,
		NoPrune:       c.noPrune,
		CustomerOnly:  c.customerOnly,
	})
}

// HumanizeI18nLeaf turns CamelCase or snake_case field names into readable English titles.
func HumanizeI18nLeaf(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur.WriteRune(r)
	}
	flush()

	for i, tok := range tokens {
		low := strings.ToLower(tok)
		if acr, ok := i18nAcronyms[low]; ok {
			tokens[i] = acr
			continue
		}
		rs := []rune(low)
		if len(rs) > 0 {
			rs[0] = unicode.ToUpper(rs[0])
		}
		tokens[i] = string(rs)
	}
	return strings.Join(tokens, " ")
}

// RunGenI18n syncs en/grid.json (preserving manual overrides and pruning removed keys)
// and scaffolds missing translations as "" in all sibling locale folders.
func RunGenI18n(localesDir string, strict bool) core.Err {
	return RunGenI18nWithOptions(GenI18nOptions{
		LocalesDir: localesDir,
		Strict:     strict,
	})
}

// RunGenI18nWithOptions syncs en/grid.json and sibling locale folders using configurable
// extra OLAP catalog directories and optional pruning behavior.
func RunGenI18nWithOptions(opts GenI18nOptions) core.Err {
	localesDir := opts.LocalesDir
	if strings.TrimSpace(localesDir) == "" {
		localesDir = defaultLocalesDir
	}
	enDefaults, err := collectCanonicalGridI18nKeys(opts.ExtraOLAPDirs, opts.CustomerOnly)
	if err != nil {
		return core.AsErr(ErrExecutionFail, fmt.Sprintf("geni18n key collection failed: %v", err))
	}

	enPath := filepath.Join(localesDir, "en", "grid.json")
	existingEn, err := readGridLocaleJSON(enPath)
	if err != nil {
		return core.AsErr(ErrExecutionFail, fmt.Sprintf("failed reading %s: %v", enPath, err))
	}

	nextEn := make(map[string]string, len(enDefaults))
	if opts.NoPrune {
		for k, cur := range existingEn {
			nextEn[k] = cur
		}
	}
	for k, defVal := range enDefaults {
		if cur, ok := existingEn[k]; ok && strings.TrimSpace(cur) != "" {
			nextEn[k] = cur
		} else {
			nextEn[k] = defVal
		}
	}
	if err := writeGridLocaleJSON(enPath, nextEn); err != nil {
		return core.AsErr(ErrExecutionFail, fmt.Sprintf("failed writing %s: %v", enPath, err))
	}

	entries, err := os.ReadDir(localesDir)
	if err != nil {
		return core.AsErr(ErrExecutionFail, fmt.Sprintf("failed reading locales dir %s: %v", localesDir, err))
	}
	var langs []string
	for _, e := range entries {
		if e.IsDir() && e.Name() != "en" && !strings.HasPrefix(e.Name(), ".") {
			langs = append(langs, e.Name())
		}
	}
	sort.Strings(langs)

	var missingReport []string
	for _, lang := range langs {
		targetPath := filepath.Join(localesDir, lang, "grid.json")
		existingTarget, err := readGridLocaleJSON(targetPath)
		if err != nil {
			return core.AsErr(ErrExecutionFail, fmt.Sprintf("failed reading %s: %v", targetPath, err))
		}
		nextTarget := make(map[string]string, len(nextEn))
		if opts.NoPrune {
			for k, val := range existingTarget {
				nextTarget[k] = val
			}
		}
		missingCount := 0
		for k, enVal := range nextEn {
			val := existingTarget[k]
			if strings.TrimSpace(val) == "" {
				if opts.CustomerOnly {
					val = enVal
				} else {
					missingCount++
				}
			}
			nextTarget[k] = val
		}
		if opts.NoPrune {
			for k := range existingTarget {
				if _, inEn := nextEn[k]; !inEn && strings.TrimSpace(nextTarget[k]) == "" {
					missingCount++
				}
			}
		}
		if err := writeGridLocaleJSON(targetPath, nextTarget); err != nil {
			return core.AsErr(ErrExecutionFail, fmt.Sprintf("failed writing %s: %v", targetPath, err))
		}
		if missingCount > 0 {
			missingReport = append(missingReport, fmt.Sprintf("%s=%d", lang, missingCount))
		}
	}

	if opts.Strict && len(missingReport) > 0 {
		return WithExitCode(1, core.AsErr(ErrExecutionFail, fmt.Sprintf("geni18n strict check failed: missing grid translations (%s)", strings.Join(missingReport, ", "))))
	}
	return nil
}
