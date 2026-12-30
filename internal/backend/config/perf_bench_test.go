package config

import (
	"fmt"
	"testing"

	"wada-desktop-go/internal/backend/store"
)

func seedConfig(b *testing.B) *Service {
	b.Helper()
	st, err := store.Open(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	for i := 0; i < 8; i++ {
		for _, k := range []string{KeyInstructions, KeyModelDefault, KeyModeDefault, KeyDisabledTools} {
			val := `"some instructions for scope"`
			switch k {
			case KeyModelDefault:
				val = `{"provider":"anthropic","id":"claude"}`
			case KeyModeDefault:
				val = `"ask"`
			case KeyDisabledTools:
				val = `["bash","fetch"]`
			}
			row := store.ScopedConfigRow{Key: k, Mode: ModeOverride, ValueJSON: val}
			if i == 0 {
				row.ScopeKind = ScopeGlobal
			} else {
				row.ScopeKind = ScopeProject
				row.ScopeID = fmt.Sprintf("prj_%d", i)
			}
			if err := st.SetScopedConfig(b.Context(), row); err != nil {
				b.Fatal(err)
			}
		}
	}
	s := NewService(st)
	// Warm any migration/pragma path before measuring.
	if _, err := s.Effective(b.Context(), Scopes{Project: "prj_1", Workspace: "wks_1", Session: "ses_1"}); err != nil {
		b.Fatal(err)
	}
	return s
}

func BenchmarkEffective(b *testing.B) {
	s := seedConfig(b)
	chain := Scopes{Project: "prj_1", Workspace: "wks_1", Session: "ses_1"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Effective(b.Context(), chain); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEffectiveNoConfig(b *testing.B) {
	st, err := store.Open(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	s := NewService(st)
	chain := Scopes{Project: "prj_1", Workspace: "wks_1", Session: "ses_1"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Effective(b.Context(), chain); err != nil {
			b.Fatal(err)
		}
	}
}
