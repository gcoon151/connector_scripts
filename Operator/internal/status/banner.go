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

// Package status provides security-hardened, domain-segmented visual status pipeline
// generation with ANSI color badges and status glyphs for CLI inspection (oc describe).
//
// Security guarantees:
//   1. Zero credential exposure: This package operates purely on high-level state representations
//      and conditions. It never accepts, formats, or stores secrets, API keys, or tokens.
//   2. Input sanitization: All user-supplied or external strings are sanitized against control
//      character and ANSI escape sequence injection to prevent terminal hijacking or forge attacks.
//   3. Deterministic & pure: Functions are side-effect-free, safe for concurrent use, and perform no I/O.
package status

import (
	"fmt"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ANSI terminal formatting constants
const (
	ansiReset  = "\033[0m"
	ansiBold   = "\033[1m"
	ansiWhite  = "\033[37m"
	ansiGray   = "\033[90m"
	ansiRed    = "\033[31m"
	ansiGreen  = "\033[32m"
	ansiYellow = "\033[33m"

	bgRed    = "\033[41m"
	bgGreen  = "\033[42m"
	bgYellow = "\033[43m"
	bgGray   = "\033[100m"

	// Glyphs
	GlyphPass     = "✓"
	GlyphProgress = "⟳"
	GlyphWarn     = "▲"
	GlyphFail     = "✗"
	GlyphPending  = "⋯"
	GlyphPaused   = "⏸"

	// Connectors
	ArrowNormal  = " ──▶ "
	ArrowBlocked = " ──X "
)

// StageColor defines the visual urgency of a lifecycle domain.
type StageColor int

const (
	ColorGray StageColor = iota
	ColorGreen
	ColorYellow
	ColorRed
)

// Stage represents one isolated functional domain in the operator pipeline.
type Stage struct {
	Domain string
	Glyph  string
	Label  string
	Color  StageColor
}

// Icon returns a Unicode color circle glyph representing the stage health.
// Using UTF-8 emojis/glyphs ensures clean rendering in `oc describe` without
// getting mangled by Kubernetes printer escape-character sanitization (^[[1m...).
func (s Stage) Icon() string {
	switch s.Color {
	case ColorGreen:
		return "🟢"
	case ColorYellow:
		return "🟡"
	case ColorRed:
		return "🔴"
	default:
		return "⚪"
	}
}

// Render returns a clean bracketed badge with Unicode status color and glyph.
func (s Stage) Render() string {
	label := Sanitize(s.Label)
	return fmt.Sprintf("[%s %s %s]", s.Icon(), s.Glyph, label)
}

// RenderPlain returns a plain text badge without color emojis.
func (s Stage) RenderPlain() string {
	label := Sanitize(s.Label)
	return fmt.Sprintf("[%s %s]", s.Glyph, label)
}

// Pipeline models the four core domains of the cloud-to-cluster operator pattern:
// 1. Credentials/Auth -> 2. Cloud Provisioning -> 3. In-Cluster Workload -> 4. Endpoint Traffic Flow
type Pipeline struct {
	Auth     Stage
	Cloud    Stage
	Workload Stage
	Traffic  Stage
	Blocked  bool // true if a failure in an earlier stage halts downstream processing
}

// Render formats the complete pipeline with Unicode status colors and arrows.
func (p Pipeline) Render() string {
	arrow := " ──▶ "
	return p.Auth.Render() + arrow + p.Cloud.Render() + arrow + p.Workload.Render() + arrow + p.Traffic.Render()
}

// RenderPlain formats the complete pipeline in pure text.
func (p Pipeline) RenderPlain() string {
	arrow := " ──▶ "
	return p.Auth.RenderPlain() + arrow + p.Cloud.RenderPlain() + arrow + p.Workload.RenderPlain() + arrow + p.Traffic.RenderPlain()
}

// ansiRegex matches ANSI escape sequences to prevent terminal injection attacks.
var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// Sanitize strips any control characters, raw newlines, and ANSI escape codes from input strings.
func Sanitize(input string) string {
	if input == "" {
		return ""
	}
	// Strip existing ANSI codes first
	cleaned := ansiRegex.ReplaceAllString(input, "")

	// Filter out non-printable/control bytes (keep standard printable runes and space)
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		if r >= 32 && r != 127 { // Printable ASCII and Unicode runes
			b.WriteRune(r)
		}
	}
	res := b.String()
	// Bound max length to prevent resource exhaustion
	if len(res) > 200 {
		return res[:197] + "..."
	}
	return res
}

// BuildPipeline constructs the domain pipeline state from standard Kubernetes conditions.
func BuildPipeline(conds []metav1.Condition, agentsAvailable int32, agentsWanted int32, isDeleting bool) Pipeline {
	condMap := make(map[string]metav1.Condition, len(conds))
	for _, c := range conds {
		condMap[c.Type] = c
	}

	keyPres := condMap["APIKeyPresent"]
	keyVal := condMap["APIKeyValid"]
	connRdy := condMap["ConnectorReady"]
	agentRdy := condMap["AgentsReady"]

	p := Pipeline{}

	// -------------------------------------------------------------
	// Domain 1: Authentication & Credentials
	// -------------------------------------------------------------
	p.Auth.Domain = "Auth"
	switch {
	case keyPres.Status == metav1.ConditionFalse:
		p.Auth.Glyph = GlyphFail
		p.Auth.Label = "1. Auth: Missing Key"
		p.Auth.Color = ColorRed
		p.Blocked = true
	case keyVal.Status == metav1.ConditionFalse:
		p.Auth.Glyph = GlyphFail
		p.Auth.Label = "1. Auth: Key Revoked"
		p.Auth.Color = ColorRed
		p.Blocked = true
	case keyVal.Status == metav1.ConditionTrue:
		p.Auth.Glyph = GlyphPass
		p.Auth.Label = "1. Auth: Valid"
		p.Auth.Color = ColorGreen
	case keyVal.Reason == "NotChecked":
		p.Auth.Glyph = GlyphPending
		p.Auth.Label = "1. Auth: (spec.connectorID)"
		p.Auth.Color = ColorGray
	default:
		if keyPres.Status == metav1.ConditionTrue {
			p.Auth.Glyph = GlyphProgress
			p.Auth.Label = "1. Auth: Verifying..."
			p.Auth.Color = ColorYellow
		} else {
			p.Auth.Glyph = GlyphPending
			p.Auth.Label = "1. Auth"
			p.Auth.Color = ColorGray
		}
	}

	// -------------------------------------------------------------
	// Domain 2: Cloud Service (Satellite Connector)
	// -------------------------------------------------------------
	p.Cloud.Domain = "Connector"
	if isDeleting {
		switch connRdy.Reason {
		case "DeleteBlockedNoAPIKey", "DeleteBlockedInvalidAPIKey":
			p.Cloud.Glyph = GlyphPaused
			p.Cloud.Label = "2. Connector: Delete Blocked"
			p.Cloud.Color = ColorRed
			p.Blocked = true
		case "ConnectorDeleting", "DeleteRetrying":
			p.Cloud.Glyph = GlyphProgress
			p.Cloud.Label = "2. Connector: Deleting..."
			p.Cloud.Color = ColorYellow
		default:
			p.Cloud.Glyph = GlyphPending
			p.Cloud.Label = "2. Connector: Stopped"
			p.Cloud.Color = ColorGray
		}
	} else {
		switch {
		case p.Blocked || keyPres.Status != metav1.ConditionTrue || keyVal.Status == metav1.ConditionFalse:
			p.Cloud.Glyph = GlyphPending
			p.Cloud.Label = "2. Cloud Connector"
			p.Cloud.Color = ColorGray
		case connRdy.Status == metav1.ConditionTrue:
			p.Cloud.Glyph = GlyphPass
			p.Cloud.Label = "2. Cloud Connector: Ready"
			p.Cloud.Color = ColorGreen
		case connRdy.Reason == "OrderFailed" || connRdy.Reason == "LookupFailed":
			p.Cloud.Glyph = GlyphFail
			p.Cloud.Label = "2. Cloud Connector: Failed"
			p.Cloud.Color = ColorRed
			p.Blocked = true
		default:
			p.Cloud.Glyph = GlyphProgress
			p.Cloud.Label = "2. Cloud Connector: Ordering..."
			p.Cloud.Color = ColorYellow
		}
	}

	// -------------------------------------------------------------
	// Domain 3: In-Cluster Workload (Agents)
	// -------------------------------------------------------------
	p.Workload.Domain = "Agents"
	if isDeleting {
		p.Workload.Glyph = GlyphPending
		p.Workload.Label = "3. In-Cluster Agents: Stopped"
		p.Workload.Color = ColorGray
	} else {
		if p.Cloud.Color != ColorGreen {
			p.Workload.Glyph = GlyphPending
			p.Workload.Label = "3. In-Cluster Agents"
			p.Workload.Color = ColorGray
		} else {
			if agentsWanted <= 0 {
				agentsWanted = 3
			}
			if agentRdy.Status == metav1.ConditionTrue {
				if agentsAvailable < 3 && agentsWanted < 3 {
					p.Workload.Glyph = GlyphWarn
					p.Workload.Label = fmt.Sprintf("3. Agents: %d/%d Ready (3 rec.)", agentsAvailable, agentsWanted)
					p.Workload.Color = ColorYellow
				} else {
					p.Workload.Glyph = GlyphPass
					p.Workload.Label = fmt.Sprintf("3. Agents: %d/%d Connected", agentsAvailable, agentsWanted)
					p.Workload.Color = ColorGreen
				}
			} else {
				p.Workload.Glyph = GlyphProgress
				p.Workload.Label = fmt.Sprintf("3. Agents: %d/%d Starting...", agentsAvailable, agentsWanted)
				p.Workload.Color = ColorYellow
			}
		}
	}

	// -------------------------------------------------------------
	// Domain 4: Satellite Connector Endpoint Traffic Flow
	// -------------------------------------------------------------
	p.Traffic.Domain = "Traffic"
	trafCond := condMap["EndpointTraffic"]
	if isDeleting {
		p.Traffic.Glyph = GlyphPending
		p.Traffic.Label = "4. Traffic: Stopped"
		p.Traffic.Color = ColorGray
	} else if p.Workload.Color != ColorGreen && p.Workload.Color != ColorYellow {
		p.Traffic.Glyph = GlyphPending
		p.Traffic.Label = "4. Traffic"
		p.Traffic.Color = ColorGray
	} else {
		switch {
		case trafCond.Status == metav1.ConditionTrue:
			p.Traffic.Glyph = GlyphPass
			p.Traffic.Label = "4. Traffic: Flowing (200 OK)"
			p.Traffic.Color = ColorGreen
		case trafCond.Status == metav1.ConditionFalse && trafCond.Reason == "TrafficError":
			p.Traffic.Glyph = GlyphWarn
			p.Traffic.Label = "4. Traffic: Flow Error"
			p.Traffic.Color = ColorYellow
		default:
			p.Traffic.Glyph = GlyphPending
			p.Traffic.Label = "4. Traffic: Idle"
			p.Traffic.Color = ColorGray
		}
	}

	return p
}

// FormatConditionMessage prepends the pipeline banner to any human-readable message.
func FormatConditionMessage(pipeline Pipeline, detailMessage string) string {
	banner := pipeline.Render()
	if detailMessage == "" {
		return banner
	}
	return banner + "\n\n" + detailMessage
}
