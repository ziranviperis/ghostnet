package main

import (
	"log/slog"
	"time"

	"github.com/ziranviperis/ghostnet/internal/identity"
	"github.com/ziranviperis/ghostnet/internal/peer"
	"github.com/ziranviperis/ghostnet/internal/persist"
	"github.com/ziranviperis/ghostnet/internal/tui"
)

// historyLoadLimit 是每次装回界面的最大条数。磁盘上留得多、内存里装得少，是因为
// 界面只需要"最近聊过什么"，而翻更早的消息属于另一件事。
const historyLoadLimit = 200

// historyStore 是聊天记录与手动节点表的落盘适配层。
//
// 它把"写失败怎么办"收敛成一条规则：只记 Warn，绝不让落盘问题影响收发消息——
// 磁盘满或者权限不对，不该变成消息发不出去。
type historyStore struct {
	dir persist.Dir
}

// openHistory 在启用时打开存储，并把上次手动添加的节点恢复进节点表。
//
// 返回 nil 表示这次不记录（--no-history，或者目录不可用）。所有调用方只需判空。
func openHistory(noHistory bool, store *peer.Store) *historyStore {
	if noHistory {
		slog.Info("history disabled", "reason", "--no-history")
		return nil
	}

	root, err := identity.ConfigDir()
	if err != nil {
		slog.Warn("history disabled: no config dir", "err", err)
		return nil
	}
	dir, err := persist.Open(root)
	if err != nil {
		slog.Warn("history disabled: cannot open store", "err", err)
		return nil
	}

	h := &historyStore{dir: dir}

	peers, err := dir.LoadPeers()
	if err != nil {
		slog.Warn("cannot restore peers", "err", err)
		return h
	}
	for _, p := range peers {
		for _, ep := range p.Endpoints {
			store.AddManual(p.ID, p.Name, ep.Endpoint)
		}
	}
	if len(peers) > 0 {
		slog.Info("peers restored", "count", len(peers))
	}
	return h
}

// appendInbound 记录一条收到的消息。
func (h *historyStore) appendInbound(peerID, body string) {
	if err := h.dir.AppendChat(peerID, persist.Entry{At: time.Now(), Body: body}); err != nil {
		slog.Warn("cannot append history", "peer", peerID, "err", err)
	}
}

// appendOutbound 记录一条自己发出的消息。
func (h *historyStore) appendOutbound(peerID, body string) {
	if err := h.dir.AppendChat(peerID, persist.Entry{At: time.Now(), Self: true, Body: body}); err != nil {
		slog.Warn("cannot append history", "peer", peerID, "err", err)
	}
}

// savePeers 把手动添加的地址写进 peers.json。
func (h *historyStore) savePeers(store *peer.Store) {
	if err := h.dir.SavePeers(store.Snapshot()); err != nil {
		slog.Warn("cannot save peers", "err", err)
	}
}

// historyLoader 构造给界面读旧消息的函数；没启用时返回 nil，界面据此完全不读盘。
func historyLoader(h *historyStore) func(string) []tui.HistoryEntry {
	if h == nil {
		return nil
	}
	return func(peerID string) []tui.HistoryEntry {
		entries, err := h.dir.LoadChat(peerID, historyLoadLimit)
		if err != nil {
			slog.Warn("cannot load history", "peer", peerID, "err", err)
			return nil
		}
		out := make([]tui.HistoryEntry, 0, len(entries))
		for _, e := range entries {
			out = append(out, tui.HistoryEntry{At: e.At, Self: e.Self, Body: e.Body})
		}
		return out
	}
}
