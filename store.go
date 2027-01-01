package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	errNotFound = errors.New("not found")
	errExists   = errors.New("order already exists")
)

var buckets = []string{"meta", "merchants", "orders", "ledger", "withdrawals", "refunds", "notifylogs", "callbacklogs"}

type store struct{ db *bolt.DB }

func openStore(path string) (*store, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败（是否已有其他实例在运行？）: %w", err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, name := range buckets {
			if _, e := tx.CreateBucketIfNotExists([]byte(name)); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{db: db}, nil
}

func (s *store) close() { _ = s.db.Close() }

func newID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + hex.EncodeToString(b)
}

func putJSON(b *bolt.Bucket, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), data)
}

func getJSON(b *bolt.Bucket, key string, v any) error {
	data := b.Get([]byte(key))
	if data == nil {
		return errNotFound
	}
	return json.Unmarshal(data, v)
}

func listJSON[T any](b *bolt.Bucket) ([]T, error) {
	out := []T{}
	err := b.ForEach(func(_, v []byte) error {
		var item T
		if e := json.Unmarshal(v, &item); e != nil {
			return e
		}
		out = append(out, item)
		return nil
	})
	return out, err
}

// ---------- 安装配置 ----------

// installConfig 返回落库的安装配置；第二个返回值表示是否已经装好。
func (s *store) installConfig() (installConfig, bool) {
	var ic installConfig
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("meta")), "install", &ic)
	})
	return ic, err == nil && ic.InstalledAt > 0
}

func (s *store) saveInstallConfig(ic installConfig) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("meta")), "install", ic)
	})
}

// ---------- 全局设置 ----------

func (s *store) settings() settings {
	st := settings{GlobalFeeRate: "6", SettleDays: 1}
	_ = s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("meta")), "settings", &st)
	})
	if st.GlobalFeeRate == "" {
		st.GlobalFeeRate = "6"
	}
	return st
}

func (s *store) saveSettings(st settings) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("meta")), "settings", st)
	})
}

// ---------- 商户 ----------

func (s *store) merchant(pid string) (merchant, error) {
	var m merchant
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("merchants")), pid, &m)
	})
	return m, err
}

func (s *store) merchants() ([]merchant, error) {
	var out []merchant
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[merchant](tx.Bucket([]byte("merchants")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, err
}

func (s *store) saveMerchant(m merchant) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("merchants")), m.PID, m)
	})
}

// ---------- 订单 ----------

func orderKey(pid, outTradeNo string) string { return pid + "|" + outTradeNo }

func (s *store) createOrder(o order) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("orders"))
		k := orderKey(o.PID, o.OutTradeNo)
		if b.Get([]byte(k)) != nil {
			return errExists
		}
		return putJSON(b, k, o)
	})
}

func (s *store) order(pid, outTradeNo string) (order, error) {
	var o order
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("orders")), orderKey(pid, outTradeNo), &o)
	})
	return o, err
}

func (s *store) orderByNo(outTradeNo string) (order, error) {
	var found order
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("orders")).ForEach(func(k, v []byte) error {
			parts := strings.SplitN(string(k), "|", 2)
			if len(parts) == 2 && parts[1] == outTradeNo {
				return json.Unmarshal(v, &found)
			}
			return nil
		})
	})
	if err != nil {
		return found, err
	}
	if found.OutTradeNo == "" {
		return found, errNotFound
	}
	return found, nil
}

func (s *store) orderByTradeNo(tradeNo string) (order, error) {
	var found order
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("orders")).ForEach(func(_, v []byte) error {
			var o order
			if e := json.Unmarshal(v, &o); e != nil {
				return e
			}
			if o.TradeNo == tradeNo {
				found = o
			}
			return nil
		})
	})
	if err != nil {
		return found, err
	}
	if found.OutTradeNo == "" {
		return found, errNotFound
	}
	return found, nil
}

func (s *store) orders() ([]order, error) {
	var out []order
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[order](tx.Bucket([]byte("orders")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, err
}

func (s *store) saveOrder(o order) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("orders")), orderKey(o.PID, o.OutTradeNo), o)
	})
}

// ---------- 流水 / 提现 / 退款 / 通知日志 ----------

func (s *store) addLedger(l ledger) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("ledger")), l.ID, l)
	})
}

func (s *store) ledger(pid string) ([]ledger, error) {
	var out []ledger
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[ledger](tx.Bucket([]byte("ledger")))
		return e
	})
	if pid != "" {
		filtered := out[:0]
		for _, l := range out {
			if l.PID == pid {
				filtered = append(filtered, l)
			}
		}
		out = filtered
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, err
}

func (s *store) addWithdrawal(w withdrawal) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("withdrawals")), w.ID, w)
	})
}

func (s *store) withdrawals() ([]withdrawal, error) {
	var out []withdrawal
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[withdrawal](tx.Bucket([]byte("withdrawals")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, err
}

func (s *store) withdrawal(id string) (withdrawal, error) {
	var w withdrawal
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("withdrawals")), id, &w)
	})
	return w, err
}

func (s *store) addRefundCase(r refundCase) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("refunds")), r.ID, r)
	})
}

func (s *store) refundCases() ([]refundCase, error) {
	var out []refundCase
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[refundCase](tx.Bucket([]byte("refunds")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, err
}

func (s *store) addNotifyLog(l notifyLog) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("notifylogs")), l.ID, l)
	})
}

func (s *store) notifyLogs() ([]notifyLog, error) {
	var out []notifyLog
	err := s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[notifyLog](tx.Bucket([]byte("notifylogs")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	if len(out) > 300 {
		out = out[:300]
	}
	return out, err
}

// balanceOf 返回商户账上净额（含未到 D+N 的部分）。
func (s *store) balanceOf(pid string) (int64, error) {
	ls, err := s.ledger(pid)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, l := range ls {
		total += l.Amount
	}
	wds, err := s.withdrawals()
	if err != nil {
		return 0, err
	}
	for _, w := range wds {
		if w.PID == pid && w.Status != "rejected" {
			total -= w.Amount
		}
	}
	return total, nil
}

// availableForWithdraw 只统计已过 D+N 的入账，扣掉提现占用。
func (s *store) availableForWithdraw(pid string, now int64) (int64, error) {
	ls, err := s.ledger(pid)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, l := range ls {
		if l.AvailableAt <= now {
			total += l.Amount
		}
	}
	wds, err := s.withdrawals()
	if err != nil {
		return 0, err
	}
	for _, w := range wds {
		if w.PID == pid && w.Status != "rejected" {
			total -= w.Amount
		}
	}
	return total, nil
}

// dNAt 返回 paid_at 所属日期之后第 n 天的零点（东八区），n=1 即原来的 D+1。
func dNAt(paidAt int64, n int) int64 {
	if n < 1 || n > maxSettleDays {
		n = 1
	}
	loc := time.FixedZone("CST", 8*3600)
	t := time.Unix(paidAt, 0).In(loc)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	return day.Add(time.Duration(n) * 24 * time.Hour).Unix()
}

func (s *store) addCallbackLog(l callbackLog) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("callbacklogs"))
		if e := putJSON(b, l.ID, l); e != nil {
			return e
		}
		// 只留最近 300 条，避免数据卷无限增长
		keys := [][]byte{}
		_ = b.ForEach(func(k, _ []byte) error { keys = append(keys, append([]byte(nil), k...)); return nil })
		if len(keys) > 300 {
			sort.Slice(keys, func(i, j int) bool { return string(keys[i]) < string(keys[j]) })
			for _, k := range keys[:len(keys)-300] {
				_ = b.Delete(k)
			}
		}
		return nil
	})
}

func (s *store) callbackLogs() []callbackLog {
	var out []callbackLog
	_ = s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[callbackLog](tx.Bucket([]byte("callbacklogs")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}
