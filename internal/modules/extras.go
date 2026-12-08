/*
 * ● YukkiMusic
 * ○ A high-performance engine for streaming music in Telegram voicechats.
 *
 * Copyright (C) 2026 TheTeamVivek
 *
 * This program is free software: you can redistribute it and/or modify it under the
 * terms of the GNU General Public License as published by the Free Software Foundation,
 * either version 3 of the License, or (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful, but WITHOUT ANY
 * WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A
 * PARTICULAR PURPOSE. See the GNU General Public License for more details.
 *
 * Repository: https://github.com/TheTeamVivek/YukkiMusic
 */

package modules

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"

	"strings"
	"sync"
	"time"
	"unicode/utf16"

	td "github.com/AshokShau/gotdbot"

	"yukkimusic/config"
	"yukkimusic/internal/locales"
	"yukkimusic/internal/utils"
)

// ---------- همسة (whisper) ----------

type whisper struct {
	targetID   int64
	targetName string
	senderID   int64
	senderName string
	text       string
}

var whispers sync.Map // id -> whisper

func newWhisperID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func userDisplayName(c *td.Client, userID int64, fallback string) string {
	u, err := c.GetUser(userID)
	if err != nil || u == nil {
		return fallback
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" {
		return fallback
	}
	return name
}

// utf16Slice extracts the entity text: TDLib entity offsets are UTF-16 units.
func utf16Slice(s string, off, length int32) string {
	u := utf16.Encode([]rune(s))
	if off < 0 || length <= 0 || int(off+length) > len(u) {
		return ""
	}
	return string(utf16.Decode(u[off : off+length]))
}

// resolveWhisperTarget finds the target user from a reply or a mention
// entity, and returns the remaining whisper text.
func resolveWhisperTarget(c *td.Client, m *td.Message, body string) (targetID int64, text string) {
	if rid := m.ReplyToMessageID(); rid > 0 {
		if rm, err := c.GetMessage(m.ChatID(), rid); err == nil && rm != nil {
			targetID = rm.SenderID()
		}
		return targetID, strings.TrimSpace(body)
	}

	mt, ok := m.Content.(*td.MessageText)
	if !ok {
		return 0, strings.TrimSpace(body)
	}
	for _, e := range mt.Text.Entities {
		switch t := e.Type.(type) {
		case *td.TextEntityTypeMentionName:
			text = strings.TrimSpace(strings.Replace(body, utf16Slice(mt.Text.Text, e.Offset, e.Length), "", 1))
			return t.UserId, text
		case *td.TextEntityTypeMention:
			username := strings.TrimPrefix(utf16Slice(mt.Text.Text, e.Offset, e.Length), "@")
			chat, err := c.SearchPublicChat(username)
			if err != nil || chat == nil {
				return 0, ""
			}
			text = strings.TrimSpace(strings.Replace(body, utf16Slice(mt.Text.Text, e.Offset, e.Length), "", 1))
			return chat.Id, text
		}
	}
	return 0, strings.TrimSpace(body)
}

func whisperHandler(c *td.Client, m *td.Message) error {
	chatID := m.ChatID()
	if m.IsPrivate() {
		m.ReplyText(c, F(chatID, "tag_only_groups"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}

	_, body, _ := strings.Cut(strings.TrimSpace(m.GetText()), " ")
	targetID, text := resolveWhisperTarget(c, m, body)

	if targetID == 0 {
		m.ReplyText(c, F(chatID, "whisper_usage"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}
	if targetID == m.SenderID() {
		m.ReplyText(c, F(chatID, "whisper_self"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}
	if text == "" {
		m.ReplyText(c, F(chatID, "whisper_empty"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}
	if r := []rune(text); len(r) > 500 {
		text = string(r[:500])
	}

	me, _ := c.GetMe()
	if me != nil && targetID == me.Id {
		m.ReplyText(c, F(chatID, "whisper_usage"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}

	w := whisper{
		targetID:   targetID,
		targetName: userDisplayName(c, targetID, "صديقنا"),
		senderID:   m.SenderID(),
		senderName: userDisplayName(c, m.SenderID(), "مجهول"),
		text:       text,
	}
	id := newWhisperID()
	whispers.Store(id, w)

	markup := &td.ReplyMarkupInlineKeyboard{
		Rows: [][]td.InlineKeyboardButton{{{
			Text: F(chatID, "whisper_button"),
			Type: &td.InlineKeyboardButtonTypeCallback{Data: []byte("w:" + id)},
		}}},
	}
	m.ReplyText(c, F(chatID, "whisper_post", locales.Arg{
		"sender": mentionHTML(w.senderName, w.senderID),
		"target": mentionHTML(w.targetName, w.targetID),
	}), &td.SendMessageOpts{ParseMode: "HTML", ReplyMarkup: markup})
	return nil
}

func whisperCallback(c *td.Client, u *td.UpdateNewCallbackQuery) error {
	data, ok := u.Payload.(*td.CallbackQueryPayloadData)
	if !ok {
		u.Answer(c, "", nil)
		return nil
	}
	id := strings.TrimPrefix(string(data.Data), "w:")
	val, found := whispers.Load(id)
	if !found {
		u.Answer(c, F(u.ChatId, "whisper_expired"), &td.CallbackAnswerOpts{ShowAlert: true})
		return nil
	}
	w := val.(whisper)
	if u.SenderUserId != w.targetID {
		u.Answer(c, F(u.ChatId, "whisper_not_for_you"), &td.CallbackAnswerOpts{ShowAlert: true})
		return nil
	}
	text := w.text
	if r := []rune(text); len(r) > 190 {
		text = string(r[:190]) + "..."
	}
	u.Answer(c, text, &td.CallbackAnswerOpts{ShowAlert: true})
	return nil
}

// ---------- تاك (tag all) ----------

const tagAllMaxMembers = 200

var tagAllRunning sync.Map // chatID -> bool

func tagAllHandler(c *td.Client, m *td.Message) error {
	chatID := m.ChatID()
	if m.IsPrivate() {
		m.ReplyText(c, F(chatID, "tag_only_groups"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}
	if !isAdminOrAuth(c, chatID, m.SenderID()) {
		m.ReplyRichMessageHTML(c, F(chatID, adminDeniedKey(chatID)), nil)
		return nil
	}
	if _, loaded := tagAllRunning.LoadOrStore(chatID, true); loaded {
		m.ReplyText(c, F(chatID, "tag_busy"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}

	chat, err := c.GetChat(chatID)
	if err != nil || chat == nil {
		tagAllRunning.Delete(chatID)
		return nil
	}
	sg, ok := chat.Type.(*td.ChatTypeSupergroup)
	if !ok {
		tagAllRunning.Delete(chatID)
		m.ReplyText(c, F(chatID, "tag_only_groups"), &td.SendMessageOpts{ParseMode: "HTML"})
		return nil
	}

	_, header, _ := strings.Cut(strings.TrimSpace(m.GetText()), " ")
	header = strings.TrimSpace(header)
	if header == "" {
		header = F(chatID, "tag_default_text")
	}

	go runTagAll(c, m, sg.SupergroupId, header)
	return nil
}

func runTagAll(c *td.Client, m *td.Message, supergroupID int64, header string) {
	chatID := m.ChatID()
	defer tagAllRunning.Delete(chatID)

	me, _ := c.GetMe()

	// Collect up to tagAllMaxMembers human members.
	type member struct {
		id   int64
		name string
	}
	var members []member
	var offset int32
	for len(members) < tagAllMaxMembers {
		page, err := c.GetSupergroupMembers(200, supergroupID, &td.GetSupergroupMembersOpts{Offset: offset})
		if err != nil {
			utils.Log.Errorf("tagall: GetSupergroupMembers failed: %v", err)
			break
		}
		if len(page.Members) == 0 {
			break
		}
		for _, cm := range page.Members {
			su, ok := cm.MemberId.(*td.MessageSenderUser)
			if !ok {
				continue
			}
			if me != nil && su.UserId == me.Id {
				continue
			}
			u, err := c.GetUser(su.UserId)
			if err != nil || u == nil {
				continue
			}
			if _, isBot := u.Type.(*td.UserTypeBot); isBot {
				continue
			}
			name := strings.TrimSpace(u.FirstName + " " + u.LastName)
			if name == "" {
				continue // deleted account
			}
			members = append(members, member{id: u.Id, name: name})
			if len(members) >= tagAllMaxMembers {
				break
			}
		}
		offset += int32(len(page.Members))
		if int(offset) >= int(page.TotalCount) {
			break
		}
	}

	if len(members) == 0 {
		m.ReplyText(c, F(chatID, "tag_no_members"), &td.SendMessageOpts{ParseMode: "HTML"})
		return
	}

	const chunk = 10
	for i := 0; i < len(members); i += chunk {
		end := i + chunk
		if end > len(members) {
			end = len(members)
		}
		var b strings.Builder
		if i == 0 {
			b.WriteString(header)
			b.WriteString("\n\n")
		}
		for _, mb := range members[i:end] {
			b.WriteString(mentionHTML(mb.name, mb.id))
			b.WriteString(" ")
		}
		_, err := c.SendMessage(chatID, strings.TrimSpace(b.String()), &td.SendMessageOpts{ParseMode: "HTML"})
		if err != nil {
			if fw := getFloodWait(err); fw > 0 {
				time.Sleep(time.Duration(fw) * time.Second)
				_, err = c.SendMessage(chatID, strings.TrimSpace(b.String()), &td.SendMessageOpts{ParseMode: "HTML"})
			}
			if err != nil {
				utils.Log.Errorf("tagall: send chunk failed: %v", err)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

// ---------- المطور (developer card) ----------

func devHandler(c *td.Client, m *td.Message) error {
	name := userDisplayName(c, config.OwnerID, "الملوكي")

	// Card layout per the owner's reference design:
	//   • Dev Bot ↦ Music
	//   —————
	//   • Dev ↦ <name, clickable>
	//   • Bio ↦ <bio> | @username
	// plus one inline button carrying his name, linked to his profile.
	devURL := "tg://user?id=" + strconv.FormatInt(config.OwnerID, 10)

	head := "• Dev Bot ↦ Music\n—————\n• Dev ↦ "
	var tail strings.Builder
	var username, bio string
	if u, err := c.GetUser(config.OwnerID); err == nil && u != nil &&
		u.Usernames != nil && len(u.Usernames.ActiveUsernames) > 0 {
		username = "@" + u.Usernames.ActiveUsernames[0]
	}
	if info, err := c.GetUserFullInfo(config.OwnerID); err == nil && info != nil &&
		info.Bio != nil {
		bio = info.Bio.Text
	}
	switch {
	case bio != "" && username != "":
		tail.WriteString("\n• Bio ↦ " + bio + " | " + username)
	case bio != "":
		tail.WriteString("\n• Bio ↦ " + bio)
	case username != "":
		tail.WriteString("\n• Bio ↦ " + username)
	}

	caption := head + name + tail.String()
	offset := int32(len(utf16.Encode([]rune(head))))
	length := int32(len(utf16.Encode([]rune(name))))
	entities := []td.TextEntity{
		{Offset: offset, Length: length, Type: &td.TextEntityTypeTextUrl{Url: devURL}},
	}
	markup := &td.ReplyMarkupInlineKeyboard{
		Rows: [][]td.InlineKeyboardButton{{{
			Text: name,
			Type: &td.InlineKeyboardButtonTypeUrl{Url: devURL},
		}}},
	}

	// Best effort: send his profile photo with the card as caption. Profile
	// photos are public, so the bot can always fetch them when they exist.
	if photos, err := c.GetUserProfilePhotos(1, config.OwnerID, nil); err == nil && photos != nil && len(photos.Photos) > 0 {
		if fileID := largestPhotoFileID(photos.Photos[0]); fileID != "" {
			if _, err := m.ReplyPhoto(c, &td.InputFileRemote{Id: fileID}, &td.SendPhotoOpts{
				Caption:         caption,
				CaptionEntities: entities,
				ReplyMarkup:     markup,
			}); err == nil {
				return nil
			}
		}
	}

	m.ReplyText(c, caption, &td.SendMessageOpts{Entities: entities, ReplyMarkup: markup})
	return nil
}

// largestPhotoFileID returns the remote file id of the biggest variant.
func largestPhotoFileID(photo td.ChatPhoto) string {
	best := ""
	var bestSize int64
	for _, s := range photo.Sizes {
		if s.Photo == nil || s.Photo.Remote == nil {
			continue
		}
		if s.Photo.Size >= bestSize {
			bestSize = s.Photo.Size
			best = s.Photo.Remote.Id
		}
	}
	return best
}

// ---------- الاشتراك الإجباري (forced channel subscription) ----------

const forceSubChannel = "Eltorky_1_7_5"

type forceSubEntry struct {
	ok      bool
	expires time.Time
}

var (
	forceSubChatID int64
	forceSubCache  sync.Map // userID -> forceSubEntry
)

func forceSubResolve(c *td.Client) int64 {
	if forceSubChatID != 0 {
		return forceSubChatID
	}
	chat, err := c.SearchPublicChat(forceSubChannel)
	if err != nil || chat == nil {
		utils.Log.Errorf("forcesub: failed to resolve @%s: %v", forceSubChannel, err)
		return 0
	}
	forceSubChatID = chat.Id
	return forceSubChatID
}

// isSubscribed reports whether the user may use bot commands. Everyone but
// the owner must be a member of the forced channel. Results are cached for
// one minute to keep GetChatMember traffic low.
func isSubscribed(c *td.Client, userID int64) bool {
	if userID == config.OwnerID {
		return true
	}
	// Negative sender ids are groups/channels: anonymous group admins post as
	// the group itself, and only admins can do that - let them through.
	if userID < 0 {
		return true
	}
	if v, ok := forceSubCache.Load(userID); ok {
		if e := v.(forceSubEntry); time.Now().Before(e.expires) {
			return e.ok
		}
	}

	channelID := forceSubResolve(c)
	if channelID == 0 {
		return true // channel unresolvable; fail open, keep the bot working
	}

	ok := false
	member, err := c.GetChatMember(channelID, &td.MessageSenderUser{UserId: userID})
	switch {
	case err != nil:
		if strings.Contains(err.Error(), "CHAT_ADMIN_REQUIRED") {
			// The bot cannot check membership until it is a channel admin.
			// Fail open so commands keep working, and make noise in the logs.
			utils.Log.Errorf("forcesub: bot is not admin in @%s - gate is OPEN: %v", forceSubChannel, err)
			return true
		}
		ok = false
	default:
		switch st := member.Status.(type) {
		case *td.ChatMemberStatusMember, *td.ChatMemberStatusAdministrator, *td.ChatMemberStatusCreator:
			ok = true
		case *td.ChatMemberStatusRestricted:
			ok = st.IsMember
		}
	}

	if !ok {
		utils.Log.Infof("forcesub: blocked user %d", userID)
	}
	forceSubCache.Store(userID, forceSubEntry{ok: ok, expires: time.Now().Add(time.Minute)})
	return ok
}

func sendForceSubPrompt(c *td.Client, m *td.Message) {
	chatID := m.ChatID()
	markup := &td.ReplyMarkupInlineKeyboard{
		Rows: [][]td.InlineKeyboardButton{{{
			Text: F(chatID, "forcesub_button"),
			Type: &td.InlineKeyboardButtonTypeUrl{Url: "https://t.me/" + forceSubChannel},
		}}},
	}
	m.ReplyText(c, F(chatID, "forcesub_prompt"), &td.SendMessageOpts{ParseMode: "HTML", ReplyMarkup: markup})
}
