/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package status

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSanitize(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain text untouched",
			input: "1. Auth: Valid",
			want:  "1. Auth: Valid",
		},
		{
			name:  "strips ANSI color injection attempt",
			input: "Evil \033[31mRed Alert\033[0m Message",
			want:  "Evil Red Alert Message",
		},
		{
			name:  "strips non-printable control chars and CR",
			input: "Hello\x00\x07\x1b\rWorld",
			want:  "HelloWorld",
		},
		{
			name:  "truncates excessively long input",
			input: strings.Repeat("A", 300),
			want:  strings.Repeat("A", 197) + "...",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Sanitize(tt.input)
			if got != tt.want {
				t.Errorf("Sanitize(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestBuildPipeline_States(t *testing.T) {
	tests := []struct {
		name            string
		conds           []metav1.Condition
		agentsAvailable int32
		agentsWanted    int32
		isDeleting      bool
		wantAuthGlyph   string
		wantAuthColor   StageColor
		wantCloudGlyph  string
		wantCloudColor  StageColor
		wantWorkGlyph   string
		wantWorkColor   StageColor
		wantPlainSub    string
	}{
		{
			name: "Fresh Install - Missing API Key",
			conds: []metav1.Condition{
				{Type: "APIKeyPresent", Status: metav1.ConditionFalse, Reason: "APIKeyMissing"},
				{Type: "APIKeyValid", Status: metav1.ConditionUnknown, Reason: "NoAPIKey"},
				{Type: "ConnectorReady", Status: metav1.ConditionFalse, Reason: "WaitingForAPIKey"},
				{Type: "AgentsReady", Status: metav1.ConditionFalse, Reason: "WaitingForAPIKey"},
			},
			agentsAvailable: 0,
			agentsWanted:    3,
			isDeleting:      false,
			wantAuthGlyph:   GlyphFail,
			wantAuthColor:   ColorRed,
			wantCloudGlyph:  GlyphPending,
			wantCloudColor:  ColorGray,
			wantWorkGlyph:   GlyphPending,
			wantWorkColor:   ColorGray,
			wantPlainSub:    "[✗ 1. Auth: Missing Key] ──▶ [⋯ 2. Cloud Connector] ──▶ [⋯ 3. In-Cluster Agents] ──▶ [⋯ 4. Traffic]",
		},
		{
			name: "Key Present, Ordering Connector",
			conds: []metav1.Condition{
				{Type: "APIKeyPresent", Status: metav1.ConditionTrue, Reason: "APIKeyFound"},
				{Type: "APIKeyValid", Status: metav1.ConditionTrue, Reason: "APIKeyAccepted"},
				{Type: "ConnectorReady", Status: metav1.ConditionFalse, Reason: "Ordering"},
				{Type: "AgentsReady", Status: metav1.ConditionFalse, Reason: "WaitingForConnector"},
			},
			agentsAvailable: 0,
			agentsWanted:    3,
			isDeleting:      false,
			wantAuthGlyph:   GlyphPass,
			wantAuthColor:   ColorGreen,
			wantCloudGlyph:  GlyphProgress,
			wantCloudColor:  ColorYellow,
			wantWorkGlyph:   GlyphPending,
			wantWorkColor:   ColorGray,
			wantPlainSub:    "[✓ 1. Auth: Valid] ──▶ [⟳ 2. Cloud Connector: Ordering...] ──▶ [⋯ 3. In-Cluster Agents] ──▶ [⋯ 4. Traffic]",
		},
		{
			name: "Connector Ready, Agents Caution (<3 replicas on <3 workers)",
			conds: []metav1.Condition{
				{Type: "APIKeyPresent", Status: metav1.ConditionTrue, Reason: "APIKeyFound"},
				{Type: "APIKeyValid", Status: metav1.ConditionTrue, Reason: "APIKeyAccepted"},
				{Type: "ConnectorReady", Status: metav1.ConditionTrue, Reason: "ConnectorOrdered"},
				{Type: "AgentsReady", Status: metav1.ConditionTrue, Reason: "AgentsAvailable"},
			},
			agentsAvailable: 2,
			agentsWanted:    2,
			isDeleting:      false,
			wantAuthGlyph:   GlyphPass,
			wantAuthColor:   ColorGreen,
			wantCloudGlyph:  GlyphPass,
			wantCloudColor:  ColorGreen,
			wantWorkGlyph:   GlyphWarn,
			wantWorkColor:   ColorYellow,
			wantPlainSub:    "[✓ 1. Auth: Valid] ──▶ [✓ 2. Cloud Connector: Ready] ──▶ [▲ 3. Agents: 2/2 Ready (3 rec.)] ──▶ [⋯ 4. Traffic: Idle]",
		},
		{
			name: "Fully Healthy with Endpoint Traffic Flowing",
			conds: []metav1.Condition{
				{Type: "APIKeyPresent", Status: metav1.ConditionTrue, Reason: "APIKeyFound"},
				{Type: "APIKeyValid", Status: metav1.ConditionTrue, Reason: "APIKeyAccepted"},
				{Type: "ConnectorReady", Status: metav1.ConditionTrue, Reason: "ConnectorOrdered"},
				{Type: "AgentsReady", Status: metav1.ConditionTrue, Reason: "AgentsAvailable"},
				{Type: "EndpointTraffic", Status: metav1.ConditionTrue, Reason: "TrafficFlowing"},
			},
			agentsAvailable: 3,
			agentsWanted:    3,
			isDeleting:      false,
			wantAuthGlyph:   GlyphPass,
			wantAuthColor:   ColorGreen,
			wantCloudGlyph:  GlyphPass,
			wantCloudColor:  ColorGreen,
			wantWorkGlyph:   GlyphPass,
			wantWorkColor:   ColorGreen,
			wantPlainSub:    "[✓ 1. Auth: Valid] ──▶ [✓ 2. Cloud Connector: Ready] ──▶ [✓ 3. Agents: 3/3 Connected] ──▶ [✓ 4. Traffic: Flowing (200 OK)]",
		},
		{
			name: "Revoked Key during deletion (Delete Blocked)",
			conds: []metav1.Condition{
				{Type: "APIKeyPresent", Status: metav1.ConditionTrue, Reason: "APIKeyFound"},
				{Type: "APIKeyValid", Status: metav1.ConditionFalse, Reason: "APIKeyRejected"},
				{Type: "ConnectorReady", Status: metav1.ConditionFalse, Reason: "DeleteBlockedInvalidAPIKey"},
				{Type: "AgentsReady", Status: metav1.ConditionFalse, Reason: "Stopped"},
			},
			agentsAvailable: 0,
			agentsWanted:    3,
			isDeleting:      true,
			wantAuthGlyph:   GlyphFail,
			wantAuthColor:   ColorRed,
			wantCloudGlyph:  GlyphPaused,
			wantCloudColor:  ColorRed,
			wantWorkGlyph:   GlyphPending,
			wantWorkColor:   ColorGray,
			wantPlainSub:    "[✗ 1. Auth: Key Revoked] ──▶ [⏸ 2. Connector: Delete Blocked] ──▶ [⋯ 3. In-Cluster Agents: Stopped] ──▶ [⋯ 4. Traffic: Stopped]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := BuildPipeline(tt.conds, tt.agentsAvailable, tt.agentsWanted, tt.isDeleting)

			if p.Auth.Glyph != tt.wantAuthGlyph || p.Auth.Color != tt.wantAuthColor {
				t.Errorf("Auth Stage = (%q, %v), want (%q, %v)", p.Auth.Glyph, p.Auth.Color, tt.wantAuthGlyph, tt.wantAuthColor)
			}
			if p.Cloud.Glyph != tt.wantCloudGlyph || p.Cloud.Color != tt.wantCloudColor {
				t.Errorf("Cloud Stage = (%q, %v), want (%q, %v)", p.Cloud.Glyph, p.Cloud.Color, tt.wantCloudGlyph, tt.wantCloudColor)
			}
			if p.Workload.Glyph != tt.wantWorkGlyph || p.Workload.Color != tt.wantWorkColor {
				t.Errorf("Workload Stage = (%q, %v), want (%q, %v)", p.Workload.Glyph, p.Workload.Color, tt.wantWorkGlyph, tt.wantWorkColor)
			}

			plain := p.RenderPlain()
			if plain != tt.wantPlainSub {
				t.Errorf("RenderPlain() = %q, want %q", plain, tt.wantPlainSub)
			}

			rendered := p.Render()
			if !strings.Contains(rendered, "──▶") {
				t.Errorf("Render() is missing arrow formatting: %q", rendered)
			}
		})
	}
}

func TestFormatConditionMessage(t *testing.T) {
	p := Pipeline{
		Auth:     Stage{Glyph: GlyphPass, Label: "1. Auth: Valid", Color: ColorGreen},
		Cloud:    Stage{Glyph: GlyphPass, Label: "2. Cloud Connector: Ready", Color: ColorGreen},
		Workload: Stage{Glyph: GlyphPass, Label: "3. Agents: 3/3 Connected", Color: ColorGreen},
		Traffic:  Stage{Glyph: GlyphPass, Label: "4. Traffic: Flowing (200 OK)", Color: ColorGreen},
	}

	detail := "Connector 'default' exists in IBM Cloud with 3 agents running."
	msg := FormatConditionMessage(p, detail)

	if !strings.Contains(msg, "🟢") {
		t.Errorf("FormatConditionMessage should contain green circle: %q", msg)
	}
	if !strings.Contains(msg, detail) {
		t.Errorf("FormatConditionMessage should contain detail text: %q", msg)
	}
}
