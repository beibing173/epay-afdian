package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	errNotFound = errors.New("not found")
	errExists   = errors.New("order already exists")
	// 页面时间一律按东八区渲染，不依赖容器 TZ；与 dNAt 的结算口径保持一致。
	cstZone = time.FixedZone("CST", 8*3600)
)

func fmtTime(unix int64, layout string) string {
	return time.Unix(unix, 0).In(cstZone).Format(layout)
}

var buckets = []string{"meta", "merchants", "orders", "ledger", "withdrawals", "refunds",
	"notifylogs", "callbacklogs", "suspects", "webhookevents", "runtimeevents"}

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
	st := settings{GlobalFeeRate: "6", SettleDays: 1, ReconcileMin: 5,
		AfdianFeeRate: "6", BackupHours: 6, BackupKeep: 7}
	_ = s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("meta")), "settings", &st)
	})
	if st.GlobalFeeRate == "" {
		st.GlobalFeeRate = "6"
	}
	return st
}

// ---------- 定时任务时间戳（让改设置不用重启容器） ----------

func (s *store) metaTime(key string) int64 {
	var v int64
	_ = s.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte("meta")).Get([]byte(key)); b != nil {
			v, _ = strconv.ParseInt(string(b), 10, 64)
		}
		return nil
	})
	return v
}

func (s *store) setMetaTime(key string, v int64) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Put([]byte(key), []byte(strconv.FormatInt(v, 10)))
	})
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

// creditOrderTx 把「判重 → 标记已支付 → 写账单流水 → 关闭疑似订单」放进同一个写事务。
// bbolt 的写事务是串行的，所以 Webhook / 定时对账 / 回调重放 / 人工认领同时到达时，
// 只有第一个能真正入账，其余读到 cur.Paid 就直接返回，不会重复记流水或重复通知。
// 返回 credited 表示本次是否真的入账（false 即幂等命中）。
func (s *store) creditOrderTx(o order, afdianTradeNo string, now, avail int64, feeMode string) (bool, error) {
	var credited bool
	err := s.db.Update(func(tx *bolt.Tx) error {
		orders := tx.Bucket([]byte("orders"))
		key := orderKey(o.PID, o.OutTradeNo)
		var cur order
		if err := getJSON(orders, key, &cur); err != nil {
			return err
		}
		if cur.Paid {
			return nil // 已入账，幂等
		}
		cur.Paid, cur.PaidAt, cur.Status = true, now, "paid"
		cur.NotifyState, cur.NextNotify, cur.NotifyTries = "pending", now, 0
		cur.AfdianTradeNo = afdianTradeNo
		if err := putJSON(orders, key, cur); err != nil {
			return err
		}
		ledgers := tx.Bucket([]byte("ledger"))
		id := newID()
		if err := putJSON(ledgers, id, ledger{
			ID: id, PID: cur.PID, OrderNo: cur.OutTradeNo, Kind: "order",
			Amount: cur.Money, Note: "订单入账", CreatedAt: now, AvailableAt: avail,
		}); err != nil {
			return err
		}
		if feeMode == feeModeMerchant && cur.FeeAmount > 0 {
			fid := newID()
			if err := putJSON(ledgers, fid, ledger{
				ID: fid, PID: cur.PID, OrderNo: cur.OutTradeNo, Kind: "fee",
				Amount: -cur.FeeAmount, Note: "手续费（" + cur.FeeRate + "%）",
				CreatedAt: now, AvailableAt: avail,
			}); err != nil {
				return err
			}
		}
		sb := tx.Bucket([]byte("suspects"))
		cs, err := listJSON[suspectCase](sb)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if c.AfdianTradeNo == afdianTradeNo && c.Status == "pending" {
				c.Status, c.HandledAt = "claimed", now
				if err := putJSON(sb, c.ID, c); err != nil {
					return err
				}
			}
		}
		credited = true
		return nil
	})
	if err != nil {
		return false, err // 事务回滚时不能把 credited 报成成功
	}
	return credited, nil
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
	loc := cstZone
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

// ---------- 疑似订单 ----------

func (s *store) addSuspect(c suspectCase) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket([]byte("suspects")), c.ID, c)
	})
}

func (s *store) suspect(id string) (suspectCase, error) {
	var c suspectCase
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("suspects")), id, &c)
	})
	return c, err
}

func (s *store) suspects() []suspectCase {
	var out []suspectCase
	_ = s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[suspectCase](tx.Bucket([]byte("suspects")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// findSuspect 按爱发电订单号找一条还没处理的疑似订单，避免重复堆积。
func (s *store) findSuspect(tradeNo string) (suspectCase, bool) {
	for _, c := range s.suspects() {
		if c.AfdianTradeNo == tradeNo && c.Status == "pending" {
			return c, true
		}
	}
	return suspectCase{}, false
}

// ---------- 原始回调正文（用于重放） ----------

func (s *store) addWebhookEvent(e webhookEvent) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("webhookevents"))
		if err := putJSON(b, e.ID, e); err != nil {
			return err
		}
		keys := [][]byte{}
		_ = b.ForEach(func(k, _ []byte) error { keys = append(keys, append([]byte(nil), k...)); return nil })
		if len(keys) > 50 {
			sort.Slice(keys, func(i, j int) bool { return string(keys[i]) < string(keys[j]) })
			for _, k := range keys[:len(keys)-50] {
				_ = b.Delete(k)
			}
		}
		return nil
	})
}

func (s *store) webhookEvent(id string) (webhookEvent, error) {
	var e webhookEvent
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("webhookevents")), id, &e)
	})
	return e, err
}

func (s *store) webhookEvents() []webhookEvent {
	var out []webhookEvent
	_ = s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[webhookEvent](tx.Bucket([]byte("webhookevents")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// ---------- 运行事件 ----------

func (s *store) addRuntimeEvent(e runtimeEvent) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("runtimeevents"))
		if err := putJSON(b, e.ID, e); err != nil {
			return err
		}
		keys := [][]byte{}
		_ = b.ForEach(func(k, _ []byte) error { keys = append(keys, append([]byte(nil), k...)); return nil })
		if len(keys) > 200 {
			sort.Slice(keys, func(i, j int) bool { return string(keys[i]) < string(keys[j]) })
			for _, k := range keys[:len(keys)-200] {
				_ = b.Delete(k)
			}
		}
		return nil
	})
}

func (s *store) runtimeEvents() []runtimeEvent {
	var out []runtimeEvent
	_ = s.db.View(func(tx *bolt.Tx) error {
		var e error
		out, e = listJSON[runtimeEvent](tx.Bucket([]byte("runtimeevents")))
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// ---------- 数据库备份 ----------

func (s *store) backupDir() string {
	return filepath.Join(filepath.Dir(s.db.Path()), "backups")
}

// backup 用 bolt 的事务快照复制，不锁死正在跑的服务；返回备份文件绝对路径。
func (s *store) backup(keep int) (string, error) {
	dir := s.backupDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("epay-%s.db", fmtTime(time.Now().Unix(), "20060102-150405"))
	tmp := filepath.Join(dir, "."+name+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	err = s.db.View(func(tx *bolt.Tx) error { return tx.Copy(f) })
	if e := f.Sync(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	final := filepath.Join(dir, name)
	if err = os.Rename(tmp, final); err != nil {
		return "", err
	}
	s.pruneBackups(keep)
	return final, nil
}

func (s *store) pruneBackups(keep int) {
	if keep < 1 {
		return
	}
	entries, err := os.ReadDir(s.backupDir())
	if err != nil {
		return
	}
	names := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".db") && strings.HasPrefix(e.Name(), "epay-") {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, n := range names {
		if keep <= 0 {
			_ = os.Remove(filepath.Join(s.backupDir(), n))
			continue
		}
		keep--
	}
}

func (s *store) backups() []string {
	entries, err := os.ReadDir(s.backupDir())
	if err != nil {
		return nil
	}
	out := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".db") && strings.HasPrefix(e.Name(), "epay-") {
			info, err := e.Info()
			if err == nil {
				out = append(out, fmt.Sprintf("%s（%.1f KB）", e.Name(), float64(info.Size())/1024))
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}
