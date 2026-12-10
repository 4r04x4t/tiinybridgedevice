package main

import (
	"context"
	"log"
	"net/http"
	"time"
)

// Update handling is bounded: a handler holds a chat completion or a media
// transfer, and the router cannot afford an unlimited number of them.
const (
	tgMaxUpdateHandlers    = 4                // updates handled at once
	tgMaxBusyReplies       = 2                // "busy" answers sent at once when all handlers are taken
	tgBusyReplyTimeout     = 10 * time.Second // one "busy" answer
	tgDefaultUpdateTimeout = 4 * time.Minute  // upstream timeout assumed when none is configured
)

var (
	tgUpdateSlots = make(chan struct{}, tgMaxUpdateHandlers)
	tgBusySlots   = make(chan struct{}, tgMaxBusyReplies)
)

// tgUpdateJob is one update from an allowed sender, ready to run.
type tgUpdateJob struct {
	name       string
	chatID     int64
	from       *tgUser
	callbackID string
	run        func(ctx context.Context, tgClient *http.Client)
}

func tgUserID(user *tgUser) int64 {
	if user == nil {
		return 0
	}
	return user.ID
}

// tgUpdateJob turns an update into a job, or returns false for an update that
// has nothing to handle or comes from a sender who is not allowed.
func (b *Bridge) tgUpdateJob(u tgUpdate) (tgUpdateJob, bool) {
	allowed := parseAllowedUsers(b.cfg.TGAllowedUsers)
	if query := u.CallbackQuery; query != nil {
		if !allowed[tgUserID(query.From)] {
			b.tgLogBlocked("callback", tgUserID(query.From))
			return tgUpdateJob{}, false
		}
		job := tgUpdateJob{name: "telegram-callback", from: query.From, callbackID: query.ID}
		if query.Message != nil {
			job.chatID = query.Message.Chat.ID
		}
		job.run = func(ctx context.Context, tgClient *http.Client) { b.handleTGCallbackQuery(ctx, tgClient, query) }
		return job, true
	}
	message := u.Message
	if message == nil || !hasTGMessageContent(message) {
		return tgUpdateJob{}, false
	}
	if !allowed[tgUserID(message.From)] {
		b.tgLogBlocked("message", tgUserID(message.From))
		return tgUpdateJob{}, false
	}
	return tgUpdateJob{
		name: "telegram-message", chatID: message.Chat.ID, from: message.From,
		run: func(ctx context.Context, tgClient *http.Client) { b.handleTGMessage(ctx, tgClient, message) },
	}, true
}

func (b *Bridge) tgLogBlocked(kind string, userID int64) {
	if b.cfg.Debug {
		log.Printf("[telegram] blocked unauthorized %s user_id=%d", kind, userID)
	}
}

// tgUpdateTimeout is the deadline of one update handler: twice the upstream
// request timeout. A question may wait for the single inference slot or for a
// cold model start before the upstream timeout of its own request even
// begins, and the answer must still be delivered after that.
func (b *Bridge) tgUpdateTimeout() time.Duration {
	upstream := b.cfg.Timeout
	if upstream <= 0 {
		upstream = tgDefaultUpdateTimeout
	}
	return 2 * upstream
}

// tgDispatchUpdate runs one update in its own goroutine with its own
// deadline, so a stuck handler ends without stopping the bot. It never
// queues: when every handler slot is taken the sender is told that the bot is
// busy. It is used by both the polling loop and the webhook.
func (b *Bridge) tgDispatchUpdate(parent context.Context, tgClient *http.Client, u tgUpdate) {
	job, ok := b.tgUpdateJob(u)
	if !ok {
		return
	}
	slots := tgUpdateSlots
	select {
	case slots <- struct{}{}:
	default:
		b.tgReplyBusy(parent, tgClient, job)
		return
	}
	b.goSafe(job.name, func() {
		defer func() { <-slots }()
		ctx, cancel := context.WithTimeout(parent, b.tgUpdateTimeout())
		defer cancel()
		job.run(ctx, tgClient)
	})
}

// tgReplyBusy tells the sender that the update was not handled. The answers
// are capped as well; beyond that an update is dropped, because a goroutine
// per refused update would be the unbounded queue again.
func (b *Bridge) tgReplyBusy(parent context.Context, tgClient *http.Client, job tgUpdateJob) {
	slots := tgBusySlots
	select {
	case slots <- struct{}{}:
	default:
		if b.cfg.Debug {
			log.Printf("[telegram] busy: dropped an update from chat %d", job.chatID)
		}
		return
	}
	b.goSafe("telegram-busy-reply", func() {
		defer func() { <-slots }()
		ctx, cancel := context.WithTimeout(tgLangContext(parent, job.from), tgBusyReplyTimeout)
		defer cancel()
		text := trCtx(ctx, "telegram.busy")
		if job.callbackID != "" {
			b.tgAnswerCallbackQuery(ctx, tgClient, job.callbackID, text)
			return
		}
		b.tgSendMessage(ctx, tgClient, job.chatID, text)
	})
}
