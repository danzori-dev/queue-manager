package middleware

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"
	"golang.org/x/time/rate"

	"github.com/danzori-dev/queue-manager/internal/delivery/telegram/texts"
	"github.com/danzori-dev/queue-manager/internal/domain/access"
)

type RateLimitConfig struct {
	Burst    int
	Interval time.Duration
}

type Limiter struct {
	student RateLimitConfig
	admin   RateLimitConfig

	mu       sync.Mutex
	limiters map[access.Role]map[int64]*rate.Limiter
}

func NewLimiter(student, admin RateLimitConfig) *Limiter {
	return &Limiter{
		student: student,
		admin:   admin,
		limiters: map[access.Role]map[int64]*rate.Limiter{
			access.RoleStudent: {},
			access.RoleAdmin:   {},
		},
	}
}

func (l *Limiter) Allow(userID int64, role access.Role) bool {
	if role.AtLeast(access.RoleOwner) {
		return true
	}

	cfg, bucket := l.student, access.RoleStudent

	if role.AtLeast(access.RoleAdmin) {
		cfg, bucket = l.admin, access.RoleAdmin
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	byUser := l.limiters[bucket]

	limiter, ok := byUser[userID]
	if !ok {
		limiter = rate.NewLimiter(rate.Every(cfg.Interval), cfg.Burst)
		byUser[userID] = limiter
	}

	return limiter.Allow()
}

func RateLimit(limiter *Limiter, bot *telego.Bot, apiTimeout time.Duration, log *slog.Logger) th.Handler {
	return func(ctx *th.Context, update telego.Update) error {
		if msg := update.Message; msg != nil && msg.Chat.Type != telego.ChatTypePrivate && !th.CommandRegexp.MatchString(msg.Text) {
			return ctx.Next(update)
		}

		userID := extractUserID(update)
		if userID == 0 || update.MyChatMember != nil {
			return ctx.Next(update)
		}

		role := RoleFromContext(ctx)
		if limiter.Allow(userID, role) {
			return ctx.Next(update)
		}

		log.InfoContext(ctx, "rate limited")

		if update.CallbackQuery != nil {
			reqCtx, cancel := context.WithTimeout(ctx, apiTimeout)
			defer cancel()

			_ = bot.AnswerCallbackQuery(reqCtx, tu.CallbackQuery(update.CallbackQuery.ID).WithText(texts.TooManyRequests))
		}

		return nil
	}
}
