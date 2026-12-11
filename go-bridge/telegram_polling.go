package main

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"
)

// Update handling is bounded: a handler holds a chat completion or a media
// transfer, and the router cannot afford an unlimited number of them.
const (
	tgMaxUpdateHandlers    = 4                // updates handled at once
	tgMaxControlHandlers   = 2                // control commands and button presses handled on top of that
	tgMaxBusyReplies       = 2                // "busy" answers sent at once when all handlers are taken
	tgBusyReplyTimeout     = 10 * time.Second // one "busy" answer
	tgDefaultUpdateTimeout = 4 * time.Minute  // upstream timeout assumed when none is configured
	tgControlTimeout       = time.Minute      // one control command or button press
)

var (
	tgUpdateSlots  = make(chan struct{}, tgMaxUpdateHandlers)
	tgControlSlots = make(chan struct{}, tgMaxControlHandlers)
	tgBusySlots    = make(chan struct{}, tgMaxBusyReplies)
)

// tgControlCommands run no inference: they answer from the bridge itself or
// with one short device call. Chat messages that wait for the inference slot
// can hold every ordinary handler, and these commands are what shows the
// state of the bot or frees the queue, so they have an allowance of their
// own. A command that is not listed here is treated as inference work.
var tgControlCommands = map[string]bool{
	"/interrupt": true, "/unload": true, "/unload_all": true, "/status": true, "/health": true,
	"/running": true, "/models": true, "/usage": true, "/menu": true, "/help": true, "/start": true,
	"/whoami": true, "/new": true, "/temperature": true, "/thinking": true, "/about": true, "/donate": true, "/logs": true, "/errors": true, "/disconnects": true, "/clear_logs": true, "/hf_jobs": true, "/benchmark_runs": true, "/benchmark_results": true, "/benchmark_cancel": true,
}

// tgUpdateJob is one update from an allowed sender, ready to run.
type tgUpdateJob struct {
	name       string
	chatID     int64
	from       *tgUser
	callbackID string
	// control: a command or a button press that runs no inference.
	control bool
	longHF  bool
	run     func(ctx context.Context, tgClient *http.Client)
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
		// A forward action ("proc:") runs inference; every other button is a
		// control action.
		control := !strings.HasPrefix(strings.TrimSpace(query.Data), "proc:")
		job := tgUpdateJob{name: "telegram-callback", from: query.From, callbackID: query.ID, control: control}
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
	forwarded := isForwardedTGMessage(message)
	command := tgCommandWord(message.Text)
	return tgUpdateJob{
		name: "telegram-message", chatID: message.Chat.ID, from: message.From,
		control: tgControlCommands[command] && !forwarded,
		longHF:  (command == "/hf_load" || command == "/hf_import" || command == "/hf_inspect") && !forwarded,
		run:     func(ctx context.Context, tgClient *http.Client) { b.handleTGMessage(ctx, tgClient, message) },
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

// tgHandlerTimeout is the deadline of the handler of one job. A control job
// answers quickly or not at all, so a hung device cannot hold the control
// allowance for as long as a chat may take.
func (b *Bridge) tgHandlerTimeout(job tgUpdateJob) time.Duration {
	if job.control {
		return min(tgControlTimeout, b.tgUpdateTimeout())
	}
	if job.longHF {
		hfTimeout := b.hfTimeout()
		if hfTimeout > time.Duration(1<<63-1)-tgReplyBudget {
			return time.Duration(1<<63 - 1)
		}
		return max(b.tgUpdateTimeout(), hfTimeout+tgReplyBudget)
	}
	return b.tgUpdateTimeout()
}

// tgAcquireHandler takes a handler slot for the job without waiting and
// returns the function that frees it. A control job uses the control
// allowance first and an ordinary slot when that is taken; every other job
// uses the ordinary slots only.
func tgAcquireHandler(job tgUpdateJob) (func(), bool) {
	pools := []chan struct{}{tgUpdateSlots}
	if job.control {
		pools = []chan struct{}{tgControlSlots, tgUpdateSlots}
	}
	for _, slots := range pools {
		select {
		case slots <- struct{}{}:
			return func() { <-slots }, true
		default:
		}
	}
	return nil, false
}

// tgDispatchUpdate runs one update in its own goroutine with its own
// deadline, so a stuck handler ends without stopping the bot. It never
// queues: when every handler slot the job may use is taken, the sender is
// told that the bot is busy. It is used by both the polling loop and the
// webhook.
func (b *Bridge) tgDispatchUpdate(parent context.Context, tgClient *http.Client, u tgUpdate) {
	job, ok := b.tgUpdateJob(u)
	if !ok {
		return
	}
	release, ok := tgAcquireHandler(job)
	if !ok {
		b.tgReplyBusy(parent, tgClient, job)
		return
	}
	b.goSafe(job.name, func() {
		defer release()
		ctx, cancel := context.WithTimeout(parent, b.tgHandlerTimeout(job))
		defer cancel()
		if !job.control {
			// Inference work can take minutes: show that it is in progress.
			defer b.tgShowTyping(ctx, tgClient, job.chatID)()
		}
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
