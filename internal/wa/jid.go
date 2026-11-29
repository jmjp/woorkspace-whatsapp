package wa

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// nonDigit remove tudo que não é dígito.
var nonDigit = regexp.MustCompile(`[^0-9]`)

// ErrInvalidPhone é devolvido quando o telefone não tem um formato aceito.
var ErrInvalidPhone = errors.New("telefone inválido: use DDI + DDD + número (ex.: 5511999998888)")

// NormalizePhone transforma o telefone em dígitos E.164 sem "+".
//
// Regras:
//   - só dígitos contam ("+55 (11) 99999-8888" -> "551199999888");
//   - 10 ou 11 dígitos são interpretados como número brasileiro e ganham o DDI 55;
//   - o resultado precisa ter de 8 a 15 dígitos (faixa E.164).
func NormalizePhone(raw string) (string, error) {
	digits := nonDigit.ReplaceAllString(raw, "")
	if digits == "" {
		return "", ErrInvalidPhone
	}
	// Prefixo internacional discado 00 -> remove.
	if strings.HasPrefix(digits, "00") && len(digits) > 12 {
		digits = digits[2:]
	}
	// Número local brasileiro sem DDI.
	if len(digits) == 10 || len(digits) == 11 {
		digits = "55" + digits
	}
	if len(digits) < 8 || len(digits) > 15 {
		return "", ErrInvalidPhone
	}
	return digits, nil
}

// ParseTarget aceita um telefone (com ou sem máscara) ou um JID completo
// (5511...@s.whatsapp.net, grupo @g.us, canal @newsletter) e devolve o JID.
func ParseTarget(raw string) (types.JID, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return types.JID{}, ErrInvalidPhone
	}
	if strings.Contains(value, "@") {
		jid, err := types.ParseJID(value)
		if err != nil {
			return types.JID{}, fmt.Errorf("%w: %v", ErrInvalidPhone, err)
		}
		if jid.IsEmpty() {
			return types.JID{}, ErrInvalidPhone
		}
		return jid, nil
	}
	phone, err := NormalizePhone(value)
	if err != nil {
		return types.JID{}, err
	}
	return types.NewJID(phone, types.DefaultUserServer), nil
}

// PhoneFromJID devolve o telefone E.164 de um JID de usuário, ou "" para
// grupos/canais/LIDs (que não carregam telefone).
func PhoneFromJID(jid types.JID) string {
	switch jid.Server {
	case types.DefaultUserServer, types.LegacyUserServer:
		return jid.User
	default:
		return ""
	}
}

// BestEffortPhone tenta o JID principal e o alternativo (para o caso LID, onde
// o número real vem em SenderAlt/RecipientAlt).
func BestEffortPhone(primary, alternative types.JID) string {
	if phone := PhoneFromJID(primary); phone != "" {
		return phone
	}
	return PhoneFromJID(alternative)
}

// ChatLabel devolve um rótulo legível para o destino (telefone ou JID cru).
func ChatLabel(jid types.JID) string {
	if phone := PhoneFromJID(jid); phone != "" {
		return "+" + phone
	}
	return jid.String()
}
