package wa

import "go.mau.fi/whatsmeow/types"

// isOwnEcho recusa mensagens que são cópias da própria conta pareada: o chat da
// própria pessoa (self-chat), um remetente igual ao nosso número ou o endereço
// alternativo da própria conta. Sem isso, um eco de mensagem enviada pelo
// próprio aparelho pode disparar automação e criar loop de respostas.
func isOwnEcho(own, chat, sender, senderAlt types.JID) bool {
	if own.IsEmpty() {
		return false
	}
	if phone := PhoneFromJID(own); phone != "" {
		if BestEffortPhone(sender, senderAlt) == phone {
			return true
		}
		if PhoneFromJID(chat) == phone {
			return true
		}
	}
	if own.Server != "" && chat.Server == own.Server && chat.User == own.User {
		return true
	}
	return false
}

// isOwnEcho usa a sessão atual para decidir se a mensagem é eco da própria conta.
func (m *Manager) isOwnEcho(info types.MessageInfo) bool {
	if m.client == nil || m.client.Store == nil || m.client.Store.ID == nil {
		return false
	}
	return isOwnEcho(*m.client.Store.ID, info.Chat, info.Sender, info.SenderAlt)
}
