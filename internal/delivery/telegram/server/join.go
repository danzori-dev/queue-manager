package server

import (
	"github.com/mymmrac/telego"

	"github.com/danzori-dev/queue-manager/internal/application/queue"
	"github.com/danzori-dev/queue-manager/internal/delivery/telegram/callback"
)

func (s *Server) parseJoin(update telego.Update) (queue.NewJoinRequest, bool) {
	query := update.CallbackQuery
	if query == nil || query.Message == nil {
		return queue.NewJoinRequest{}, false
	}

	action, err := callback.ParseAction(query.Data)
	if err != nil || action.Kind != callback.ActionJoin {
		return queue.NewJoinRequest{}, false
	}

	return queue.NewJoinRequest{
		CallbackQueryID: query.ID,
		EventID:         action.EventID,
		UserID:          query.From.ID,
		Username:        query.From.Username,
	}, true
}
