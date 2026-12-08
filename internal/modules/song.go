/*
 * ● YukkiMusic
 * ○ A high-performance engine for streaming music in Telegram voicechats.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

package modules

import (
	"context"
	"errors"
	"os"

	td "github.com/AshokShau/gotdbot"

	"yukkimusic/internal/locales"
	"yukkimusic/internal/platforms"
	"yukkimusic/internal/utils"
)

// maxSongUpload is Telegram's upload cap for bots (50MB).
const maxSongUpload = 50 << 20

// songHandler downloads the requested track and sends it as an audio file
// into the chat, instead of playing it in the voice chat.
func songHandler(c *td.Client, m *td.Message) error {
	chatID := m.ChatID()

	query := extractPlayQuery(m.Text())
	if query == "" && m.ReplyToMessageID() == 0 {
		m.ReplyText(c, F(chatID, "no_song_query", locales.Arg{"cmd": getCommand(m)}), nil)
		return nil
	}

	text := F(chatID, "searching")
	if query != "" {
		text = F(chatID, "searching_query", locales.Arg{"query": utils.EscapeHTML(query)})
	}
	status, err := m.ReplyText(c, text, nil)
	if err != nil {
		return err
	}

	tracks, err := platforms.GetTracks(c, m, false)
	switch {
	case err != nil || len(tracks) == 0:
		utils.EOR(c, status, F(chatID, "no_song_found"), nil)
		if err != nil {
			utils.Log.Warnf("song: track lookup failed: %v", err)
		}
		return nil
	}
	t := tracks[0]

	utils.EOR(c, status, F(chatID, "play_downloading_song", locales.Arg{
		"title": utils.EscapeHTML(utils.ShortTitle(t.Title, 25)),
	}), nil)

	ctx, cancel := context.WithCancel(context.Background())
	beginDownload(chatID, cancel, status)
	defer finishDownload(chatID)

	path, err := platforms.Download(ctx, t, status)
	switch {
	case errors.Is(err, context.Canceled):
		utils.EOR(c, status, F(chatID, "play_download_canceled", locales.Arg{"user": "—"}), nil)
		return nil
	case err != nil:
		utils.EOR(c, status, F(chatID, "play_download_failed"), nil)
		return nil
	}

	if fi, statErr := os.Stat(path); statErr != nil || fi.Size() > maxSongUpload {
		utils.EOR(c, status, F(chatID, "song_too_big"), nil)
		return nil
	}

	_, err = m.ReplyAudio(c, &td.InputFileLocal{Path: path}, &td.SendAudioOpts{
		Title:    t.Title,
		Duration: int32(t.Duration),
	})
	if err != nil {
		utils.Log.Warnf("song: upload failed: %v", err)
		utils.EOR(c, status, F(chatID, "play_download_failed"), nil)
		return nil
	}

	status.Delete(c, &td.DeleteMessagesOpts{Revoke: true})
	return nil
}
