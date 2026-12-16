package main

import (
	"flag"
	"fmt"
	"strconv"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/split"
)

type sourceKind int

const (
	sourceNone sourceKind = iota
	sourceFlag
	sourceBunpoEnv
	sourceProvider
)

type resolvedInt struct {
	value    int
	source   sourceKind
	flagName string
	envVar   ci.EnvVar
	provider ci.Provider
}

func (r resolvedInt) isSet() bool { return r.source != sourceNone }

func (r resolvedInt) fromEnv() bool {
	return r.source == sourceBunpoEnv || r.source == sourceProvider
}

func (r resolvedInt) label() string {
	switch r.source {
	case sourceFlag:
		return fmt.Sprintf("%s is %d", r.flagName, r.value)
	case sourceBunpoEnv:
		return fmt.Sprintf("%s=%s", r.envVar.Name, r.envVar.Raw)
	case sourceProvider:
		return fmt.Sprintf("%s=%s from %s", r.envVar.Name, r.envVar.Raw, r.provider)
	default:
		return ""
	}
}

func (r resolvedInt) indexLabel() string {
	if r.source == sourceProvider && r.envVar.Raw != strconv.Itoa(r.value) {
		return fmt.Sprintf("%s=%s from %s (machine %d)", r.envVar.Name, r.envVar.Raw, r.provider, r.value)
	}

	return r.label()
}

type resolvedRunID struct {
	value  string
	origin string
}

func resolveRunID(flagSet bool, flagVal string, env ci.Env) (resolvedRunID, error) {
	if flagSet {
		if flagVal == "" {
			return resolvedRunID{}, fmt.Errorf("--run-id must not be empty")
		}

		if err := ci.ValidateRunID(flagVal); err != nil {
			return resolvedRunID{}, fmt.Errorf("--run-id=%q %v", flagVal, err)
		}

		return resolvedRunID{value: flagVal}, nil
	}

	if v := env.BunpoRunID; v.Set {
		return resolvedRunID{value: v.Raw, origin: v.Name}, v.Err
	}

	pr, ok, err := env.ProviderRunID()
	if err != nil || !ok {
		return resolvedRunID{}, err
	}
	return resolvedRunID{value: pr.Var.Raw, origin: string(pr.Provider)}, nil
}

const maxDisplayRunIDRunes = 48

// shortRunID elides the middle of long run IDs past maxDisplayRunIDRunes runes
// so both prefixes and trailing build numbers (such as Jenkins BUILD_TAG) stay
// visible in info and success lines. Error messages do not shorten run IDs.
func shortRunID(id string) string {
	runes := []rune(id)
	if len(runes) <= maxDisplayRunIDRunes {
		return id
	}

	head := (maxDisplayRunIDRunes - 1) / 2
	tail := maxDisplayRunIDRunes - 1 - head
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}

func formatRunIDInfo(id string) string {
	return strconv.Quote(shortRunID(id))
}

func formatRunIDError(id string) string {
	if id == "" {
		return "(no run ID)"
	}

	return strconv.Quote(id)
}

func runIDNote(r resolvedRunID) string {
	if r.value == "" {
		return ""
	}
	if r.origin == "" {
		return fmt.Sprintf(", run %s", formatRunIDInfo(r.value))
	}
	return fmt.Sprintf(", run %s (from %s)", formatRunIDInfo(r.value), r.origin)
}

type resolvedSpeeds struct {
	values  []split.Speed
	fromEnv bool
}

func resolveSpeeds(flagSet bool, flagVal string, env ci.Env, tot resolvedInt) (resolvedSpeeds, error) {
	var raw string
	var label string

	switch {
	case flagSet:
		if flagVal == "" {
			return resolvedSpeeds{}, fmt.Errorf("--speeds must not be empty")
		}
		raw, label = flagVal, "--speeds"

	case env.BunpoSpeeds.Set:
		raw, label = env.BunpoSpeeds.Raw, ci.EnvSpeeds

	default:
		return resolvedSpeeds{}, nil
	}

	vals, err := split.ParseSpeeds(raw)
	if err != nil {
		return resolvedSpeeds{}, fmt.Errorf("%s: %w", label, err)
	}

	if len(vals) != tot.value {
		return resolvedSpeeds{}, fmt.Errorf("%s has %d %s, but %s",
			label, len(vals), plural(len(vals), "value", "values"), tot.label())
	}

	return resolvedSpeeds{values: vals, fromEnv: !flagSet}, nil
}

func speedsNote(r resolvedSpeeds, p split.Plan) string {
	if p.DefaultSpeeds() {
		return ""
	}

	formatted := split.FormatSpeeds(p.Speeds)
	if r.fromEnv {
		return fmt.Sprintf(", speeds %s (from %s)", formatted, ci.EnvSpeeds)
	}
	return fmt.Sprintf(", speeds %s", formatted)
}

func visitedFlags(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})

	return seen
}

func resolveTotal(flagSet bool, flagVal int, env ci.Env, allowProvider bool, maxMachines int) (resolvedInt, error) {
	if flagSet {
		if flagVal < 1 || flagVal > maxMachines {
			return resolvedInt{}, fmt.Errorf("--total must be from 1 to %d", maxMachines)
		}

		return resolvedInt{value: flagVal, source: sourceFlag, flagName: "--total"}, nil
	}

	if v := env.BunpoTotal; v.Set {
		return resolvedInt{value: v.Value, source: sourceBunpoEnv, envVar: v}, v.Err
	}
	if !allowProvider {
		return resolvedInt{}, nil
	}

	shard, ok, err := env.ProviderShard()
	if err != nil || !ok {
		return resolvedInt{}, err
	}
	return resolvedInt{value: shard.Total.Value, source: sourceProvider, envVar: shard.Total, provider: shard.Provider}, nil
}

func resolveIndex(flagSet bool, flagVal int, env ci.Env, maxMachines int) (resolvedInt, error) {
	if flagSet {
		if flagVal < 0 || flagVal >= maxMachines {
			return resolvedInt{}, fmt.Errorf("--index must be from 0 to %d", maxMachines-1)
		}
		return resolvedInt{value: flagVal, source: sourceFlag, flagName: "--index"}, nil
	}

	if v := env.BunpoIndex; v.Set {
		return resolvedInt{value: v.Value, source: sourceBunpoEnv, envVar: v}, v.Err
	}

	shard, ok, err := env.ProviderShard()
	if err != nil || !ok {
		return resolvedInt{}, err
	}
	return resolvedInt{value: shard.Index.Value, source: sourceProvider, envVar: shard.Index, provider: shard.Provider}, nil
}

func mismatchedShard(idx, tot resolvedInt, env ci.Env) (ci.ProviderShard, bool) {
	if idx.source != sourceProvider || !tot.isSet() || tot.source == sourceProvider {
		return ci.ProviderShard{}, false
	}

	// resolveIndex already validated this provider's shard.
	shard, ok, err := env.ProviderShard()
	return shard, err == nil && ok && shard.Total.Value != tot.value
}

func checkProviderTotalMismatch(idx, tot resolvedInt, env ci.Env) error {
	if shard, mismatch := mismatchedShard(idx, tot, env); mismatch {
		return fmt.Errorf("%s runs %d parallel jobs (%s=%s) but %s",
			shard.Provider, shard.Total.Value, shard.Total.Name, shard.Total.Raw, tot.label())
	}
	return nil
}

func indexOrigin(idx resolvedInt) string {
	if idx.source == sourceBunpoEnv {
		return idx.envVar.Name
	}

	if idx.envVar.Raw != strconv.Itoa(idx.value) {
		return fmt.Sprintf("%s, %s=%s", idx.provider, idx.envVar.Name, idx.envVar.Raw)
	}

	return string(idx.provider)
}

func totalOrigin(tot resolvedInt) string {
	if tot.source == sourceBunpoEnv {
		return tot.envVar.Name
	}

	return string(tot.provider)
}

// sourceNote returns a parenthetical stderr note when either value came from
// the environment, or "" when all values came from flags.
func sourceNote(idx, tot resolvedInt) string {
	idxEnv := idx.fromEnv()
	totEnv := tot.fromEnv()

	switch {
	case !idxEnv && !totEnv:
		return ""

	case idxEnv && totEnv:
		if idx.source == sourceProvider && tot.source == sourceProvider && idx.provider == tot.provider {
			return fmt.Sprintf(" (from %s)", indexOrigin(idx))
		}

		if idx.source == sourceBunpoEnv && tot.source == sourceBunpoEnv {
			return fmt.Sprintf(" (from %s, %s)", ci.EnvIndex, ci.EnvTotal)
		}

		return fmt.Sprintf(" (index from %s, total from %s)", indexOrigin(idx), totalOrigin(tot))

	case idxEnv:
		if tot.isSet() {
			return fmt.Sprintf(" (index from %s)", indexOrigin(idx))
		}

		return fmt.Sprintf(" (from %s)", indexOrigin(idx))

	default:
		if idx.isSet() {
			return fmt.Sprintf(" (total from %s)", totalOrigin(tot))
		}

		return fmt.Sprintf(" (from %s)", totalOrigin(tot))
	}
}

func missingFlagHint(cmd string, p ci.Provider) string {
	if cmd == "plan" {
		switch p {
		case ci.ProviderGitHub:
			return "on GitHub Actions, set BUNPO_TOTAL in the workflow's top-level env: so the plan and matrix jobs share it, or pass --total"
		case ci.ProviderForgejo, ci.ProviderGitea:
			return fmt.Sprintf("on %s, set BUNPO_TOTAL in the workflow's top-level env: so the plan and matrix jobs share it, or pass --total", p)
		case ci.ProviderGitLab, ci.ProviderBuildkite, ci.ProviderCircleCI:
			return fmt.Sprintf("pass --total or set BUNPO_TOTAL (bunpo plan ignores %s parallel job totals)", p)
		default:
			return "pass --total or set BUNPO_TOTAL"
		}
	}

	if cmd == "record" || cmd == "queue" {
		name, flag, field := ci.EnvIndex, "--index", "job-index"
		if cmd == "queue" {
			name, flag, field = ci.EnvTotal, "--total", "job-total"
		}

		switch p {
		case ci.ProviderGitHub:
			return fmt.Sprintf("on GitHub Actions, set %s: ${{ strategy.%s }} in the job env, or pass %s", name, field, flag)
		case ci.ProviderForgejo, ci.ProviderGitea:
			return fmt.Sprintf("on %s, set %s in the job env, or pass %s", p, name, flag)
		case ci.ProviderGitLab:
			return fmt.Sprintf(`on GitLab CI, add "parallel: N" to the job, set %s, or pass %s`, name, flag)
		case ci.ProviderBuildkite:
			return fmt.Sprintf(`on Buildkite, add "parallelism: N" to the step, set %s, or pass %s`, name, flag)
		default:
			return fmt.Sprintf("pass %s or set %s", flag, name)
		}
	}

	// split (with or without --plan)
	switch p {
	case ci.ProviderGitHub:
		return "on GitHub Actions, set BUNPO_INDEX: ${{ strategy.job-index }} and BUNPO_TOTAL: ${{ strategy.job-total }} in the job env, or pass --index/--total"
	case ci.ProviderForgejo, ci.ProviderGitea:
		return fmt.Sprintf("on %s, set BUNPO_INDEX and BUNPO_TOTAL in the job env, or pass --index/--total", p)
	case ci.ProviderGitLab:
		return `on GitLab CI, add "parallel: N" to the job, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	case ci.ProviderBuildkite:
		return `on Buildkite, add "parallelism: N" to the step, set BUNPO_INDEX/BUNPO_TOTAL, or pass --index/--total`
	default:
		return "pass --index/--total or set BUNPO_INDEX/BUNPO_TOTAL"
	}
}
