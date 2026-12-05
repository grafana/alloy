package kubernetes

import (
	"bytes"
	"slices"

	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3" // Used for prometheus rulefmt compatibility instead of gopkg.in/yaml.v2

	"github.com/grafana/alloy/internal/mimir/client"
)

type MimirRuleGroupDiff struct {
	Kind    RuleGroupDiffKind
	Actual  client.MimirRuleGroup
	Desired client.MimirRuleGroup
}

type MimirRuleGroupsByNamespace map[string][]client.MimirRuleGroup
type MimirRuleGroupDiffsByNamespace map[string][]MimirRuleGroupDiff

func DiffMimirRuleGroupState(desired, actual MimirRuleGroupsByNamespace) MimirRuleGroupDiffsByNamespace {
	seenNamespaces := map[string]bool{}

	diff := make(MimirRuleGroupDiffsByNamespace)

	for namespace, desiredRuleGroups := range desired {
		seenNamespaces[namespace] = true

		actualRuleGroups := actual[namespace]
		subDiff := diffMimirRuleGroupNamespaceState(desiredRuleGroups, actualRuleGroups)

		if len(subDiff) == 0 {
			continue
		}

		diff[namespace] = subDiff
	}

	for namespace, actualRuleGroups := range actual {
		if seenNamespaces[namespace] {
			continue
		}

		subDiff := diffMimirRuleGroupNamespaceState(nil, actualRuleGroups)

		diff[namespace] = subDiff
	}

	return diff
}

func diffMimirRuleGroupNamespaceState(desired []client.MimirRuleGroup, actual []client.MimirRuleGroup) []MimirRuleGroupDiff {
	var diff []MimirRuleGroupDiff

	seenGroups := map[string]bool{}

desiredGroups:
	for _, desiredRuleGroup := range desired {
		seenGroups[desiredRuleGroup.Name] = true

		for _, actualRuleGroup := range actual {
			if desiredRuleGroup.Name == actualRuleGroup.Name {
				if equalMimirRuleGroups(desiredRuleGroup, actualRuleGroup) {
					continue desiredGroups
				}

				diff = append(diff, MimirRuleGroupDiff{
					Kind:    RuleGroupDiffKindUpdate,
					Actual:  actualRuleGroup,
					Desired: desiredRuleGroup,
				})
				continue desiredGroups
			}
		}

		diff = append(diff, MimirRuleGroupDiff{
			Kind:    RuleGroupDiffKindAdd,
			Desired: desiredRuleGroup,
		})
	}

	for _, actualRuleGroup := range actual {
		if seenGroups[actualRuleGroup.Name] {
			continue
		}

		diff = append(diff, MimirRuleGroupDiff{
			Kind:   RuleGroupDiffKindRemove,
			Actual: actualRuleGroup,
		})
	}

	return diff
}

func equalMimirRuleGroups(a, b client.MimirRuleGroup) bool {
	if len(a.Rules) != len(b.Rules) {
		return false
	}

	promqlParser := parser.NewParser(parser.Options{})
	copiedRules := false
	for i, rule := range a.Rules {
		if rule.Expr == b.Rules[i].Expr {
			continue
		}
		left, err := promqlParser.ParseExpr(rule.Expr)
		if err != nil {
			return false
		}
		right, err := promqlParser.ParseExpr(b.Rules[i].Expr)
		if err != nil || left.String() != right.String() {
			return false
		}

		// Compare the remaining fields as before, without changing the
		// expressions in either original rule group.
		if !copiedRules {
			b.Rules = slices.Clone(b.Rules)
			copiedRules = true
		}
		b.Rules[i].Expr = rule.Expr
	}

	aBuf, err := yaml.Marshal(a)
	if err != nil {
		return false
	}
	bBuf, err := yaml.Marshal(b)
	if err != nil {
		return false
	}

	return bytes.Equal(aBuf, bBuf)
}
