package wa

import (
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestIsOwnEcho(t *testing.T) {
	own := types.NewJID("554388427043", types.DefaultUserServer)

	cases := []struct {
		name      string
		chat      types.JID
		sender    types.JID
		senderAlt types.JID
		want      bool
	}{
		{
			name:   "mensagem de terceiro",
			chat:   types.NewJID("5511999998888", types.DefaultUserServer),
			sender: types.NewJID("5511999998888", types.DefaultUserServer),
			want:   false,
		},
		{
			name:   "self-chat (chat é o próprio número)",
			chat:   types.NewJID("554388427043", types.DefaultUserServer),
			sender: types.NewJID("5511999998888", types.DefaultUserServer),
			want:   true,
		},
		{
			name:   "remetente é o próprio número",
			chat:   types.NewJID("5511999998888", types.DefaultUserServer),
			sender: types.NewJID("554388427043", types.DefaultUserServer),
			want:   true,
		},
		{
			name:      "remetente alternativo é o próprio número (LID)",
			chat:      types.NewJID("1234567890", types.HiddenUserServer),
			sender:    types.NewJID("1234567890", types.HiddenUserServer),
			senderAlt: types.NewJID("554388427043", types.DefaultUserServer),
			want:      true,
		},
		{
			name:   "grupo com terceiro",
			chat:   types.NewJID("120363000000000000", types.GroupServer),
			sender: types.NewJID("5511999998888", types.DefaultUserServer),
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isOwnEcho(own, tc.chat, tc.sender, tc.senderAlt); got != tc.want {
				t.Fatalf("isOwnEcho = %v, quer %v", got, tc.want)
			}
		})
	}

	// Sem sessão pareada não há como decidir: nunca bloqueia.
	if isOwnEcho(types.JID{}, own, own, types.JID{}) {
		t.Fatal("jid próprio vazio não deveria bloquear")
	}
}
