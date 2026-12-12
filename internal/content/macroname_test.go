package content

import (
	"context"
	"strings"
	"testing"
)

type nameOnlyMacro struct{ name string }

func (m nameOnlyMacro) Name() string                                       { return m.name }
func (nameOnlyMacro) Labels() map[string]string                            { return nil }
func (nameOnlyMacro) Description() map[string]string                       { return nil }
func (nameOnlyMacro) Params() []MacroParam                                 { return nil }
func (nameOnlyMacro) HasBody() bool                                        { return false }
func (nameOnlyMacro) Render(context.Context, MacroContext) (string, error) { return "", nil }

// TestMacroNameTaken: a second plugin with the name of a macro of another
// plugin stops the start (it would replace the first one in every page);
// the same plugin may register its macro again (every site).
func TestMacroNameTaken(t *testing.T) {
	s := &Service{}
	s.RegisterMacro("a.one", nameOnlyMacro{"shared"})
	s.RegisterMacro("a.one", nameOnlyMacro{"shared"})
	defer func() {
		r := recover()
		if msg, _ := r.(string); !strings.Contains(msg, "a.one and b.two") {
			t.Fatalf("no stop for a taken name: %v", r)
		}
	}()
	s.RegisterMacro("b.two", nameOnlyMacro{"shared"})
}
