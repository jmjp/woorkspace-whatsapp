package wa

import (
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
		fail  bool
	}{
		{name: "e164 mascarado", input: "+55 (11) 99999-8888", want: "5511999998888"},
		{name: "sem ddi brasileiro", input: "11 99999-8888", want: "5511999998888"}, // 11 dígitos ganham 55
		{name: "ddi explícito", input: "5511999998888", want: "5511999998888"},
		{name: "prefixo 00", input: "005511999998888", want: "5511999998888"},
		{name: "vazio", input: "", fail: true},
		{name: "curto", input: "123", fail: true},
		{name: "longo", input: "1234567890123456", fail: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizePhone(tc.input)
			if tc.fail {
				if err == nil {
					t.Fatalf("esperava erro para %q, veio %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("erro inesperado: %v", err)
			}
			if got != tc.want {
				t.Fatalf("NormalizePhone(%q) = %q, quer %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestParseTarget(t *testing.T) {
	jid, err := ParseTarget("+55 11 99999-8888")
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if jid.Server != types.DefaultUserServer || jid.User != "5511999998888" {
		t.Fatalf("jid inesperado: %s", jid.String())
	}

	group, err := ParseTarget("120363000000000000@g.us")
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if group.Server != types.GroupServer {
		t.Fatalf("esperava grupo, veio %s", group.String())
	}

	if _, err := ParseTarget("   "); err == nil {
		t.Fatal("esperava erro para destino vazio")
	}
}

func TestPhoneFromJID(t *testing.T) {
	if got := PhoneFromJID(types.NewJID("5511999998888", types.DefaultUserServer)); got != "5511999998888" {
		t.Fatalf("telefone inesperado: %q", got)
	}
	if got := PhoneFromJID(types.NewJID("120363000000000000", types.GroupServer)); got != "" {
		t.Fatalf("grupo não deveria ter telefone, veio %q", got)
	}
	// LID não carrega telefone direto; o alternativo resolve.
	primary := types.NewJID("12345", types.HiddenUserServer)
	alternative := types.NewJID("5511999998888", types.DefaultUserServer)
	if got := BestEffortPhone(primary, alternative); got != "5511999998888" {
		t.Fatalf("esperava telefone do alternativo, veio %q", got)
	}
}
