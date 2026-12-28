package main

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// ---------------------------------------------------------------------------
// Recibos do WhatsApp
//
//  1. Mensagens que NÓS enviamos: o contato recebe (✓✓ cinza) e lê (✓✓ azul).
//     O WhatsApp avisa com events.Receipt (tipos "", "read", "played").
//  2. Conversas que VOCÊ leu em outro aparelho (celular / WhatsApp Web): o
//     WhatsApp avisa por dois caminhos — events.Receipt "read-self" e a
//     sincronização de estado do app (events.MarkChatAsRead). Tratamos os dois
//     e marcamos a conversa como lida aqui também.
// ---------------------------------------------------------------------------

func (s *Session) handleReceipt(evt *events.Receipt) {
	if s.mgr == nil {
		return
	}
	switch evt.Type {
	case types.ReceiptTypeReadSelf:
		s.syncReadFromOtherDevice(evt.Chat, evt.Timestamp, "read-self")
		return
	case types.ReceiptTypeDelivered, types.ReceiptTypeRead, types.ReceiptTypePlayed:
	default:
		return
	}
	// Recibos feitos por NÓS (outro aparelho nosso) sobre mensagens recebidas
	// não dizem nada sobre as mensagens que enviamos.
	if evt.IsFromMe || s.mgr.messages == nil || len(evt.MessageIDs) == 0 {
		return
	}
	ack := 1
	switch evt.Type {
	case types.ReceiptTypeRead:
		ack = 2
	case types.ReceiptTypePlayed:
		ack = 3
	}
	// Em grupo, o WhatsApp só mostra azul quando TODOS leram; como não
	// acompanhamos cada participante, em grupo paramos em "entregue".
	if evt.IsGroup && ack > 1 {
		ack = 1
	}
	changed, err := s.mgr.messages.UpdateAck(s.mgr.appCtx, s.id, evt.MessageIDs, ack)
	if err != nil {
		s.log.Warn("receipt: update ack failed", "err", err)
		return
	}
	if len(changed) == 0 || s.mgr.broker == nil {
		return
	}
	byChat := map[string][]string{}
	for _, c := range changed {
		byChat[c.ChatJID] = append(byChat[c.ChatJID], c.ID)
	}
	for chat, ids := range byChat {
		s.mgr.broker.emitMessageAck(s.id, chat, ids, ack)
	}
}

func (s *Session) handleMarkChatAsRead(evt *events.MarkChatAsRead) {
	if evt == nil {
		return
	}
	// "Marcar como não lida" também chega por aqui; só nos interessa o "lida".
	if evt.Action != nil && !evt.Action.GetRead() {
		return
	}
	s.syncReadFromOtherDevice(evt.JID, evt.Timestamp, "app-state")
}

// chatJIDCandidates devolve as formas possíveis (número e LID) do mesmo chat,
// já que o WhatsApp mistura os dois e nossa tabela usa a que veio na mensagem.
func (s *Session) chatJIDCandidates(ctx context.Context, jid types.JID) []string {
	out := []string{jid.String()}
	if s.client == nil || s.client.Store == nil || s.client.Store.LIDs == nil {
		return out
	}
	switch jid.Server {
	case types.HiddenUserServer:
		if pn, err := s.client.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
			out = append(out, pn.ToNonAD().String())
		}
	case types.DefaultUserServer:
		if lid, err := s.client.Store.LIDs.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() {
			out = append(out, lid.ToNonAD().String())
		}
	}
	return out
}

func (s *Session) syncReadFromOtherDevice(chat types.JID, at time.Time, source string) {
	if s.mgr == nil || s.mgr.chatMeta == nil || chat.IsEmpty() {
		return
	}
	ts := at.UnixMilli()
	if at.IsZero() || ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	ctx := s.mgr.appCtx
	marked := 0
	for _, jid := range s.chatJIDCandidates(ctx, chat) {
		// Só marca conversas que já existem aqui (evita criar chats fantasmas).
		if _, ok, _ := s.mgr.chatMeta.Get(ctx, s.id, jid); !ok {
			continue
		}
		m, err := s.mgr.chatMeta.MarkRead(ctx, s.id, jid, ts)
		if err != nil {
			s.log.Warn("read-sync: markread failed", "chat", jid, "err", err)
			continue
		}
		marked++
		if s.mgr.broker != nil {
			s.mgr.broker.emitChatMeta(m)
		}
	}
	s.log.Info("read-sync", "source", source, "chat", chat.String(), "marked", marked)
}
