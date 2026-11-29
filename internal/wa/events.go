package wa

import (
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
)

// content é o resultado da inspeção de uma mensagem recebida.
type content struct {
	Type      string
	Text      string
	MIMEType  string
	Filename  string
	Size      int64
	ReplyToID string
}

// errUnsupportedContent indica mensagem sem texto/mídia que o gateway registra
// mesmo assim (enquete, contato, localização...).
var errUnsupportedContent = errors.New("conteúdo não suportado")

// unwrapMessage desembrulha os envelopes "future proof" (efêmera, ver uma vez,
// documento com legenda) até chegar na mensagem real.
func unwrapMessage(msg *waE2E.Message) *waE2E.Message {
	for depth := 0; depth < 4 && msg != nil; depth++ {
		if inner := msg.GetEphemeralMessage().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		if inner := msg.GetViewOnceMessage().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		if inner := msg.GetViewOnceMessageV2().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		if inner := msg.GetViewOnceMessageV2Extension().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		if inner := msg.GetDocumentWithCaptionMessage().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		if inner := msg.GetEditedMessage().GetMessage(); inner != nil {
			msg = inner
			continue
		}
		break
	}
	return msg
}

// describeMessage traduz o proto em uma descrição estável. Nunca baixa mídia:
// só reporta metadados (o woorkspace decide se quer buscar o arquivo).
func describeMessage(raw *waE2E.Message) (content, error) {
	msg := unwrapMessage(raw)
	if msg == nil {
		return content{}, errUnsupportedContent
	}
	if text := strings.TrimSpace(msg.GetConversation()); text != "" {
		return content{Type: "text", Text: text}, nil
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		text := strings.TrimSpace(ext.GetText())
		out := content{
			Type: "text",
			Text: text,
		}
		if ctx := ext.GetContextInfo(); ctx != nil {
			out.ReplyToID = ctx.GetStanzaID()
		}
		if text != "" {
			return out, nil
		}
		return out, errUnsupportedContent
	}
	if image := msg.GetImageMessage(); image != nil {
		return content{
			Type: "image", Text: image.GetCaption(), MIMEType: image.GetMimetype(),
			Size:      int64(image.GetFileLength()),
			ReplyToID: replyID(image.GetContextInfo()),
		}, nil
	}
	if video := msg.GetVideoMessage(); video != nil {
		return content{
			Type: "video", Text: video.GetCaption(), MIMEType: video.GetMimetype(),
			Size:      int64(video.GetFileLength()),
			ReplyToID: replyID(video.GetContextInfo()),
		}, nil
	}
	if audio := msg.GetAudioMessage(); audio != nil {
		kind := "audio"
		if audio.GetPTT() {
			kind = "voice"
		}
		return content{
			Type: kind, MIMEType: audio.GetMimetype(), Size: int64(audio.GetFileLength()),
			ReplyToID: replyID(audio.GetContextInfo()),
		}, nil
	}
	if document := msg.GetDocumentMessage(); document != nil {
		return content{
			Type: "document", MIMEType: document.GetMimetype(), Filename: document.GetFileName(),
			Size: int64(document.GetFileLength()),
			Text: document.GetCaption(), ReplyToID: replyID(document.GetContextInfo()),
		}, nil
	}
	if sticker := msg.GetStickerMessage(); sticker != nil {
		return content{
			Type: "sticker", MIMEType: sticker.GetMimetype(), Size: int64(sticker.GetFileLength()),
			ReplyToID: replyID(sticker.GetContextInfo()),
		}, nil
	}
	if location := msg.GetLocationMessage(); location != nil {
		return content{
			Type:     "location",
			Text:     fmt.Sprintf("%f,%f", location.GetDegreesLatitude(), location.GetDegreesLongitude()),
			MIMEType: "application/vnd.whatsapp.location",
		}, nil
	}
	if contact := msg.GetContactMessage(); contact != nil {
		return content{Type: "contact", Text: contact.GetDisplayName()}, nil
	}
	if poll := msg.GetPollCreationMessage(); poll != nil {
		return content{Type: "poll", Text: poll.GetName()}, nil
	}
	if reaction := msg.GetReactionMessage(); reaction != nil {
		return content{Type: "reaction", Text: reaction.GetText()}, nil
	}
	if proto := msg.GetProtocolMessage(); proto != nil {
		return content{Type: "protocol", Text: "system"}, nil
	}
	return content{}, errUnsupportedContent
}

func replyID(ctx *waE2E.ContextInfo) string {
	if ctx == nil {
		return ""
	}
	return ctx.GetStanzaID()
}
