package skill

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/tokens"
	"github.com/stretchr/testify/require"
)

func TestUnmarshalText_Empty(t *testing.T) {
	var skill Skill
	require.Error(t, skill.UnmarshalText([]byte{}))
}

func TestUnmarshalText_NoFrontmatter(t *testing.T) {
	content := []byte(`
# No Frontmatter

This skill has no frontmatter, only body content.
`)

	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	require.Empty(t, skill.Frontmatter.Name)
	require.Empty(t, skill.Frontmatter.Description)
	require.EqualValues(t, content, skill.Body)
}

func TestUnmarshalText_QuotedString(t *testing.T) {
	content := []byte(`---
name: "my-quoted-skill"
description: "A skill with a quoted description string"
---

# Quoted Skill
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	require.Equal(t, "my-quoted-skill", skill.Frontmatter.Name)
	require.Equal(t, "A skill with a quoted description string", skill.Frontmatter.Description)
}

func TestUnmarshalText_MultilinePipe(t *testing.T) {
	content := []byte(`---
name: pipe-skill
description: |
  This is a multiline description
  that uses the pipe character.
  USE FOR: "testing multiline".
---

# Pipe Skill
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	require.Equal(t, "pipe-skill", skill.Frontmatter.Name)
	require.Contains(t, skill.Frontmatter.Description, "multiline description")
	require.Contains(t, skill.Frontmatter.Description, "USE FOR:")
}

func TestUnmarshalText_PlainUnquoted(t *testing.T) {
	content := []byte(`---
name: plain-skill
description: A plain unquoted description for the skill
---

# Plain Skill
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	require.Equal(t, "plain-skill", skill.Frontmatter.Name)
	require.Equal(t, "A plain unquoted description for the skill", skill.Frontmatter.Description)
}

func TestUnmarshalText_BodyPreserved(t *testing.T) {
	frontmatter := `---
name: body-test
description: A test skill
---`
	body := `
	# Body Test

This is the body content.

## Section

More content here.
`
	var skill Skill
	require.NoError(t, skill.UnmarshalText([]byte(frontmatter+body)))
	require.Equal(t, "body-test", skill.Frontmatter.Name)
	require.Equal(t, "A test skill", skill.Frontmatter.Description)
	require.Equal(t, body, skill.Body)
}

func TestUnmarshalText_TokensAndCharacters(t *testing.T) {
	content := []byte(`---
name: metrics-test
description: A test skill for metrics
---

# Metrics Test

Some body content here.
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	require.Greater(t, skill.Tokens, 0, "tokens should be estimated")
	require.Equal(t, len(content), skill.Characters, "characters should match raw content length")
	require.Greater(t, skill.Lines, 0, "lines should be counted")
}

func TestUnmarshalTextWithoutTokenCount(t *testing.T) {
	content := []byte(`---
name: metadata-test
description: A test skill for metadata-only parsing
---

# Metadata Test

Some body content here.
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalTextWithoutTokenCount(content))
	require.Equal(t, "metadata-test", skill.Frontmatter.Name)
	require.Equal(t, "A test skill for metadata-only parsing", skill.Frontmatter.Description)
	require.Contains(t, skill.Body, "Some body content here.")
	require.Equal(t, string(content), skill.RawContent)
	require.Zero(t, skill.Tokens)
	require.Equal(t, len(content), skill.Characters)
	require.Greater(t, skill.Lines, 0)
}

func TestUnmarshalTextWithoutTokenCount_DoesNotInitializeCounter(t *testing.T) {
	original := defaultTokenCounter
	defaultTokenCounter = func() (tokens.Counter, error) {
		return nil, errors.New("token counter should not be initialized")
	}
	t.Cleanup(func() {
		defaultTokenCounter = original
	})

	var skill Skill
	require.NoError(t, skill.UnmarshalTextWithoutTokenCount(benchmarkSkillContent))
	require.Zero(t, skill.Tokens)
	require.EqualError(t, skill.UnmarshalText(benchmarkSkillContent), "token counter should not be initialized")
}

func TestUnmarshalTextWithoutTokenCount_ParseErrors(t *testing.T) {
	var skill Skill
	require.EqualError(t, skill.UnmarshalTextWithoutTokenCount(nil), "SKILL.md is empty")
	require.EqualError(
		t,
		skill.UnmarshalTextWithoutTokenCount([]byte("---\nname: invalid")),
		"parsing frontmatter: closing frontmatter delimiter not found",
	)
}

func TestUnmarshalTextWithoutTokenCount_RejectsMalformedUTF8(t *testing.T) {
	content := []byte("---\nname: malformed\ndescription: valid\ncompatibility: ")
	content = append(content, 0xff)
	content = append(content, []byte("\n---\n# Body\n")...)

	var parsed Skill
	require.Error(t, parsed.UnmarshalTextWithoutTokenCount(content))
	require.Nil(t, parsed.FrontmatterRaw, "invalid bytes must not be repaired into an accepted compatibility value")
}

func TestUnmarshalTextWithoutTokenCount_FieldParity(t *testing.T) {
	for _, tc := range []struct {
		name, content string
	}{
		{"no frontmatter", "Hello world"},
		{"field presence", "---\nname: quoted\ndescription: 'A description'\nextra: null\nempty: ''\nzero: 0\nflag: false\n---\nBody\n"},
		{"multiline and nested", "---\nname: multiline\ndescription: |\n  First line\n  Second line\nparameters:\n  input: required\n---\n# Body\n"},
		{"CRLF", "---\r\nname: crlf\r\ndescription: Windows lines\r\n---\r\nBody\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			full := Skill{Path: "retained/SKILL.md"}
			require.NoError(t, full.UnmarshalText([]byte(tc.content)))
			metadata := full
			require.NoError(t, metadata.UnmarshalTextWithoutTokenCount([]byte(tc.content)))
			require.Zero(t, metadata.Tokens, "reusing a full parse must clear the old count")
			require.Equal(t, "retained/SKILL.md", metadata.Path)
			require.Equal(t, tc.content, metadata.RawContent)
			require.Equal(t, len(tc.content), metadata.Characters)
			if tc.name == "field presence" {
				require.Contains(t, metadata.FrontmatterRaw, "extra")
				require.Nil(t, metadata.FrontmatterRaw["extra"])
				require.Equal(t, "", metadata.FrontmatterRaw["empty"])
				require.Equal(t, 0, metadata.FrontmatterRaw["zero"])
				require.Equal(t, false, metadata.FrontmatterRaw["flag"])
			}
			full.Tokens = 0
			require.Equal(t, full, metadata, "all non-token fields, including YAML nodes, must match")
		})
	}
}

func TestUnmarshalText_FrozenTokenCount(t *testing.T) {
	// o200k_base encodes this historical input as [13225, 2375].
	var parsed Skill
	require.NoError(t, parsed.UnmarshalText([]byte("Hello world")))
	require.Equal(t, 2, parsed.Tokens)
	require.Equal(t, "Hello world", parsed.Body)
	require.Nil(t, parsed.FrontmatterRaw)
	require.Nil(t, parsed.FrontmatterNode)
	require.Equal(t, 11, parsed.Characters)
	require.Equal(t, 1, parsed.Lines)
	require.NoError(t, parsed.UnmarshalTextWithoutTokenCount([]byte("Hello world")))
	require.Zero(t, parsed.Tokens)
	require.NoError(t, parsed.UnmarshalText([]byte("Hello world")))
	require.Equal(t, 2, parsed.Tokens)
}

func TestUnmarshalTextWithoutTokenCount_ErrorParity(t *testing.T) {
	for _, content := range []string{"", " \r\n\t", "---\nname: invalid", "---\nname: [invalid\n---\n", "---\nname: []\n---\n"} {
		t.Run(content, func(t *testing.T) {
			before := Skill{Path: "retained/SKILL.md", Tokens: 7, Body: "old body"}
			full, metadata := before, before
			fullErr := full.UnmarshalText([]byte(content))
			require.Error(t, fullErr)
			require.EqualError(t, metadata.UnmarshalTextWithoutTokenCount([]byte(content)), fullErr.Error())
			require.Equal(t, before, full)
			require.Equal(t, before, metadata, "failed admission must preserve receiver state")
		})
	}
}

var benchmarkSkillContent = []byte(`---
name: benchmark-skill
description: A representative skill used to compare parsing paths
---

# Benchmark Skill

Use this skill when benchmarking skill parsing.
`)

func BenchmarkUnmarshalText(b *testing.B) {
	for b.Loop() {
		var skill Skill
		if err := skill.UnmarshalText(benchmarkSkillContent); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUnmarshalTextWithoutTokenCount(b *testing.B) {
	for b.Loop() {
		var skill Skill
		if err := skill.UnmarshalTextWithoutTokenCount(benchmarkSkillContent); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMarshalText_RoundTrip(t *testing.T) {
	content := []byte(`---
name: round-trip
description: Original description
---

# Round Trip Skill

Body content stays the same.
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))

	skill.Frontmatter.Description = "Updated description for round-trip test"

	data, err := skill.MarshalText()
	require.NoError(t, err)

	var updated Skill
	require.NoError(t, updated.UnmarshalText(data))
	require.Equal(t, "round-trip", updated.Frontmatter.Name)
	require.Equal(t, "Updated description for round-trip test", updated.Frontmatter.Description)
	require.Contains(t, updated.Body, "Body content stays the same")
}

func TestMarshalText_RoundTripViaFile(t *testing.T) {
	content := []byte(`---
name: round-trip
description: Original description
---

# Round Trip Skill

Body content stays the same.
`)
	path := filepath.Join(t.TempDir(), "SKILL.md")
	require.NoError(t, os.WriteFile(path, content, 0644))

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var skill Skill
	require.NoError(t, skill.UnmarshalText(data))

	skill.Frontmatter.Description = "Updated description for round-trip test"

	out, err := skill.MarshalText()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out, 0644))

	updatedData, err := os.ReadFile(path)
	require.NoError(t, err)

	var updated Skill
	require.NoError(t, updated.UnmarshalText(updatedData))
	require.Equal(t, "round-trip", updated.Frontmatter.Name)
	require.Equal(t, "Updated description for round-trip test", updated.Frontmatter.Description)
	require.Equal(t, skill.Body, updated.Body)
}

func TestParseFrontmatter_NoDelimiter(t *testing.T) {
	fm, _, _, body, err := parseFrontmatter("Just plain text")
	require.NoError(t, err)
	require.Empty(t, fm.Name)
	require.Contains(t, body, "Just plain text")
}

func TestParseFrontmatter_NoClosingDelimiter(t *testing.T) {
	_, _, _, _, err := parseFrontmatter("---\nname: test\nNo closing delimiter")
	require.Error(t, err)
}

func TestParseFrontmatter_ValidSimple(t *testing.T) {
	fm, _, _, body, err := parseFrontmatter("---\nname: test\n---\n\n# Body")
	require.NoError(t, err)
	require.Equal(t, "test", fm.Name)
	require.Contains(t, body, "# Body")
}

func TestMarshalText_PreservesExtraFrontmatterFields(t *testing.T) {
	content := []byte(`---
name: extra-test
description: Original description
owner: tools-team
tags:
  - utilities
  - scoring
---

# Extra Fields
`)
	var skill Skill
	require.NoError(t, skill.UnmarshalText(content))
	skill.Frontmatter.Description = "Updated description"

	data, err := skill.MarshalText()
	require.NoError(t, err)

	_, rawFrontmatter, _, _, err := parseFrontmatter(string(data))
	require.NoError(t, err)

	require.Equal(t, "tools-team", rawFrontmatter["owner"])
	require.Equal(t, []any{"utilities", "scoring"}, rawFrontmatter["tags"])
}

func TestUnmarshalText_UTF8BOM(t *testing.T) {
	t.Run("LF", func(t *testing.T) {
		content := []byte("\xef\xbb\xbf---\nname: bom-skill\ndescription: A skill saved with UTF-8 BOM\n---\n\n# BOM Skill\n")
		var s Skill
		require.NoError(t, s.UnmarshalText(content))
		require.Equal(t, "bom-skill", s.Frontmatter.Name)
		require.Equal(t, "A skill saved with UTF-8 BOM", s.Frontmatter.Description)
		require.Equal(t, "\n\n# BOM Skill\n", s.Body)
	})

	t.Run("CRLF", func(t *testing.T) {
		content := []byte("\xef\xbb\xbf---\r\nname: bom-crlf\r\ndescription: Windows Notepad skill\r\n---\r\n\r\n# Body\r\n")
		var s Skill
		require.NoError(t, s.UnmarshalText(content))
		require.Equal(t, "bom-crlf", s.Frontmatter.Name)
		require.Equal(t, "Windows Notepad skill", s.Frontmatter.Description)
		require.Equal(t, "\r\n\r\n# Body\r\n", s.Body)
	})

	t.Run("BOMOnlyIsEmpty", func(t *testing.T) {
		var s Skill
		require.Error(t, s.UnmarshalText([]byte("\xef\xbb\xbf")))
	})
}
