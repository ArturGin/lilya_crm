// Package telegram is the admin Telegram bot: it notifies linked admins when
// uploads are processed and analysed, and accepts videos sent to it.
//
// This package is business logic (commands, login, uploads, messages). The
// Bot API client it uses lives in internal/integrations/telegram.
package telegram

import tgapi "github.com/lilya/practice/internal/integrations/telegram"

// Bot API types, re-exported so the bot code reads naturally.
type (
	Client   = tgapi.Client
	APIError = tgapi.APIError
	User     = tgapi.User
	Chat     = tgapi.Chat
	Video    = tgapi.Video
	Document = tgapi.Document
	Message  = tgapi.Message
	Update   = tgapi.Update
	File     = tgapi.File
)
