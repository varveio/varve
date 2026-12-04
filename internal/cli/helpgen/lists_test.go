// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/cli/clicontract"
)

// contract is a small contract whose root page and topics render.
func contract() *clicontract.Contract {
	return &clicontract.Contract{
		Groups: []clicontract.Group{{ID: "paths", Title: "Paths"}},
		Commands: []clicontract.Command{
			{Name: "ls", Group: "paths", Summary: "List"},
			{Name: "summary", Group: "paths", Unlisted: true, Summary: "Sum"},
		},
		StartHere: []clicontract.StartLine{
			{Example: "varve ls", Help: "List"},
		},
		RootHelp: "Start here:\n{{start_here}}\n\n{{commands}}\n",
		Topics: map[string]string{
			"output":      "{{output_formats}}\n\n{{exit_codes}}\n",
			"environment": "{{environment}}\n",
		},
	}
}

func TestContractRenders(t *testing.T) {
	if _, err := rootPage(contract()); err != nil {
		t.Fatalf("rootPage: %v", err)
	}
	if _, err := topicPages(contract()); err != nil {
		t.Fatalf("topicPages: %v", err)
	}
}

func TestMarkerInlineIsAnError(t *testing.T) {
	spec := contract()
	spec.RootHelp = "Start here:\n{{start_here}}\n\nsee {{commands}}\n"
	if _, err := rootPage(spec); err == nil {
		t.Error("rootPage: a {{commands}} inside a line is accepted")
	}

	spec = contract()
	spec.Topics["environment"] = "see {{environment}}\n"
	if _, err := topicPages(spec); err == nil {
		t.Error("topicPages: an {{environment}} inside a line is accepted")
	}
}

func TestUnknownMarkerIsAnError(t *testing.T) {
	spec := contract()
	spec.RootHelp += "{{start_hear}}\n"
	if _, err := rootPage(spec); err == nil || !strings.Contains(err.Error(), "{{start_hear}}") {
		t.Errorf("rootPage with {{start_hear}}: err = %v, want one naming it", err)
	}

	spec = contract()
	spec.Topics["environment"] += "{{vocabulary_estimate}}\n"
	if _, err := topicPages(spec); err == nil || !strings.Contains(err.Error(), "{{vocabulary_estimate}}") {
		t.Errorf("topicPages with {{vocabulary_estimate}}: err = %v, want one naming it", err)
	}

	spec = contract()
	spec.TopicNames = []string{"environment", "output"}
	spec.Commands[0].Description = "Topics: {{topics}}.\n"
	if _, err := topicPages(spec); err != nil {
		t.Fatalf("topicPages with {{topics}}: %v", err)
	}
	spec.Commands[0].Description = "Topics: {{topcis}}.\n"
	if _, err := topicPages(spec); err == nil || !strings.Contains(err.Error(), "{{topcis}}") {
		t.Errorf("topicPages with {{topcis}} in a description: err = %v, want one naming it", err)
	}
}

func TestUnlistedCommandNeedsAGroup(t *testing.T) {
	for _, group := range []string{"", "nowhere"} {
		spec := contract()
		spec.Commands[1].Group = group
		_, err := rootPage(spec)
		if err == nil || !strings.Contains(err.Error(), "command summary") {
			t.Errorf("rootPage with summary in group %q: err = %v, want one naming summary", group, err)
		}
	}
}

func TestGroupTwiceIsAnError(t *testing.T) {
	spec := contract()
	spec.Groups = append(spec.Groups, clicontract.Group{ID: "paths", Title: "Paths again"})
	if _, err := rootPage(spec); err == nil {
		t.Error("rootPage: a group id listed twice is accepted")
	}
}

func TestMarkerOnlyFromTheTemplate(t *testing.T) {
	spec := contract()
	spec.RootHelp = "Start here:\n{{start_here}}\n"
	spec.StartHere = []clicontract.StartLine{
		{Example: "varve ls", Help: "List\n{{commands}}"},
	}
	if _, err := rootPage(spec); err == nil {
		t.Error("rootPage: a {{commands}} line inside a start_here help stands in for the one root_help lacks")
	}
}

func TestStartHereNeedsItsRows(t *testing.T) {
	for name, rows := range map[string][]clicontract.StartLine{
		"no row":        nil,
		"blank example": {{Example: " ", Help: "List"}},
		"neither help":  {{Example: "varve ls"}},
		"both helps":    {{Example: "varve ls", Help: "List", SummaryOf: "ls"}},
		"blank help":    {{Example: "varve ls", Help: " "}},
	} {
		spec := contract()
		spec.StartHere = rows
		if _, err := rootPage(spec); err == nil {
			t.Errorf("rootPage with %s in start_here: accepted", name)
		}
	}
}

func TestVocabularyInTopics(t *testing.T) {
	spec := contract()
	spec.Topics["cost"] = "Cost.\n\n  {{vocabulary.estimate}}\n"
	spec.Vocabulary = map[string]clicontract.Word{
		"estimate": {Term: "Estimate", Sentence: "An estimate is the monthly cost of the priced objects at the first volume tier of the list prices used."},
		"unused":   {Term: "Unused", Sentence: "This term has no help topic."},
	}
	topics, err := topicPages(spec)
	if err != nil {
		t.Fatalf("topicPages: %v", err)
	}
	want := "Cost.\n\n  Estimate\n      An estimate is the monthly cost of the priced objects at the first\n      volume tier of the list prices used.\n"
	if topics["cost"] != want {
		t.Errorf("cost topic = %q, want %q", topics["cost"], want)
	}

	for name, text := range map[string]string{
		"a key that is not an entry": "  {{vocabulary.estimate}}\n  {{vocabulary.assumed}}\n",
		"a marker inside a line":     "  {{vocabulary.estimate}}\nsee {{vocabulary.estimate}}\n",
	} {
		spec.Topics["cost"] = text
		if _, err := topicPages(spec); err == nil {
			t.Errorf("topicPages with %s: accepted", name)
		}
	}
}
