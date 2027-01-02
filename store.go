package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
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

var buckets = []string{"meta", "merchants", "orders", "ledger", "withdrawals",
	"notifylogs", "callbacklogs", "suspects", "webhookevents", "runtimeevents"}

type store struct {
	db       *bolt.DB
	backupMu sync.Mutex
}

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
		return initOrderIndexes(tx)
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{db: db}, nil
}

func (s *store) close() { _ = s.db.Close() }

func newID() string {
	b := randomBytes(5)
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

// 只有缺失安装记录才允许进入向导。损坏的安装数据不能视为全新实例。
func (s *store) installConfig() (ic installConfig, installed bool, err error) {
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("meta"))
		if e := getJSON(b, "install", &ic); e != nil {
			if e == errNotFound {
				for _, name := range []string{"orders", "merchants", "ledger"} {
					if k, _ := tx.Bucket([]byte(name)).Cursor().First(); k != nil {
						return errors.New("已有业务数据但缺少安装记录，请检查数据库")
					}
				}
				return nil
			}
			return e
		}
		if ic.InstalledAt <= 0 {
			return errors.New("安装记录不完整")
		}
		legacy := ic.AdminPass != ""
		if e := ic.protectPassword(); e != nil {
			return e
		}
		installed = true
		if legacy {
			return putJSON(b, "install", ic)
		}
		return nil
	})
	return
}

func (s *store) saveInstallConfig(ic *installConfig) error {
	if err := ic.protectPassword(); err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("meta"))
		if b.Get([]byte("install")) != nil {
			return errors.New("已完成安装，请刷新页面")
		}
		if err := putJSON(b, "install", ic); err != nil {
			return err
		}
		st := defaultSettings()
		st.GlobalFeeRate = ic.GlobalFeeRate
		return putJSON(b, "settings", st)
	})
}

// ---------- 全局设置 ----------

func defaultSettings() settings {
	return settings{GlobalFeeRate: "6", SettleDays: 1, ReconcileMin: 5, AfdianFeeRate: "6", BackupHours: 6, BackupKeep: 7}
}

func (s *store) settings() settings {
	st := defaultSettings()
	_ = s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket([]byte("meta")), "settings", &st)
	})
	// 老安装器仅写费率，其余字段全为零。后台主动关闭备份仍会保留非零的保留份数。
	if st.BackupHours == 0 && st.BackupKeep == 0 && st.ReconcileMin == 0 && st.SettleDays == 0 && st.AfdianFeeRate == "" {
		rate := st.GlobalFeeRate
		st = defaultSettings()
		st.GlobalFeeRate = rate
	}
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
	err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Put([]byte(key), []byte(strconv.FormatInt(v, 10)))
	})
	if err != nil {
		slog.Error("任务状态保存失败", "key", key, "error", err)
	}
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

func (s *store) updateRemarks(m merchant, required bool, tpl string) (fresh merchant, err error) {
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("merchants"))
		if err := getJSON(b, m.PID, &fresh); err != nil {
			return err
		}
		if fresh.Key != m.Key || fresh.Status != 1 {
			return errors.New("商户状态已变更，请重新登录")
		}
		fresh.RemarkRequired, fresh.RemarkTemplate = required, tpl
		return putJSON(b, m.PID, fresh)
	})
	return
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
		if err := indexOrder(tx, []byte(k), o, false); err != nil {
			return err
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

// creditOrderTx 把「判重 → 标记已支付 → 写账单流水 → 关闭疑似订单」放进同一个写事务。
// bbolt 的写事务是串行的，所以 Webhook / 定时对账 / 回调重放 / 人工认领同时到达时，
// 只有第一个能真正入账，其余读到 cur.Paid 就直接返回，不会重复记流水或重复通知。
// 返回 credited 表示本次是否真的入账（false 即幂等命中）。
func (s *store) creditOrderTx(o order, afdianTradeNo string, now, avail int64, claimID string, override bool) (bool, error) {
	var credited bool
	err := s.db.Update(func(tx *bolt.Tx) error {
		orders := tx.Bucket([]byte("orders"))
		key := orderKey(o.PID, o.OutTradeNo)
		var cur order
		if err := getJSON(orders, key, &cur); err != nil {
			return err
		}
		if cur.TradeNo != o.TradeNo || afdianTradeNo == "" {
			return errors.New("订单或交易号无效")
		}
		if cur.Paid {
			if cur.AfdianTradeNo != afdianTradeNo || claimID != "" {
				return errAlreadyPaid
			}
			return nil
		}
		used := tx.Bucket([]byte("by_afdian"))
		if used.Get([]byte(afdianTradeNo)) != nil {
			return errPaymentUsed
		}
		if claimID != "" {
			var c suspectCase
			if err := getJSON(tx.Bucket([]byte("suspects")), claimID, &c); err != nil {
				return err
			}
			if c.Status != "pending" || c.AfdianTradeNo != afdianTradeNo {
				return errors.New("疑似订单已处理或交易号不符")
			}
			got, err := parseCents(c.Got)
			if err != nil || got <= 0 {
				return errors.New("无法确认实际收款金额")
			}
			if got != cur.PayAmount && !override {
				return errors.New("实收与应付不符，请核实差额后明确确认")
			}
			cur.Received = got
		}
		if err := used.Put([]byte(afdianTradeNo), []byte(key)); err != nil {
			return err
		}
		if err := tx.Bucket([]byte("unpaid")).Delete([]byte(key)); err != nil {
			return err
		}
		cur.Paid, cur.PaidAt, cur.Status = true, now, "paid"
		cur.NotifyState, cur.NextNotify, cur.NotifyTries = "pending", now, 0
		cur.AfdianTradeNo = afdianTradeNo
		if err := tx.Bucket([]byte("notify_due")).Put(dueKey(cur), []byte(key)); err != nil {
			return err
		}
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
		if cur.FeeMode == feeModeMerchant && cur.FeeAmount > 0 {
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
				c.PID, c.ClaimedTradeNo = cur.PID, cur.TradeNo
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

// ---------- 流水 / 提现 / 通知日志 ----------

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

// 老日志缺少 PID，只在管理端展示。先按归属筛选，再限制条数。
func (s *store) notifyLogs(pid string) ([]notifyLog, error) {
	var out []notifyLog
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte("notifylogs")).Cursor()
		for k, v := c.Last(); k != nil && len(out) < 300; k, v = c.Prev() {
			var l notifyLog
			if err := json.Unmarshal(v, &l); err != nil {
				return err
			}
			if pid == "" || l.PID == pid {
				out = append(out, l)
			}
		}
		return nil
	})
	return out, err
}

type balance struct{ total, available int64 }

// 同一次快照计算总额和已结算金额。商户列表只需遍历一遍流水与历史提现。
func (s *store) balances(now int64) (map[string]balance, error) {
	result := make(map[string]balance)
	apply := func(pid string, amount int64, settled bool) error {
		b := result[pid]
		sum := b.total + amount
		if (amount > 0 && sum < b.total) || (amount < 0 && sum > b.total) {
			return errors.New("余额超出范围")
		}
		b.total = sum
		if settled {
			sum = b.available + amount
			if (amount > 0 && sum < b.available) || (amount < 0 && sum > b.available) {
				return errors.New("已结算金额超出范围")
			}
			b.available = sum
		}
		result[pid] = b
		return nil
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		err := tx.Bucket([]byte("ledger")).ForEach(func(_, v []byte) error {
			var l ledger
			if err := json.Unmarshal(v, &l); err != nil {
				return err
			}
			return apply(l.PID, l.Amount, l.AvailableAt <= now)
		})
		if err != nil {
			return err
		}
		return tx.Bucket([]byte("withdrawals")).ForEach(func(_, v []byte) error {
			var w withdrawal
			if err := json.Unmarshal(v, &w); err != nil {
				return err
			}
			if w.Status == "rejected" {
				return nil
			}
			if w.Amount < 0 {
				return errors.New("历史提现金额异常")
			}
			return apply(w.PID, -w.Amount, true)
		})
	})
	return result, err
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
		if tx.Bucket([]byte("by_afdian")).Get([]byte(c.AfdianTradeNo)) != nil {
			return nil
		}
		b := tx.Bucket([]byte("suspects"))
		cases, err := listJSON[suspectCase](b)
		if err != nil {
			return err
		}
		for _, prev := range cases {
			if prev.AfdianTradeNo == c.AfdianTradeNo {
				return nil
			}
		}
		return putJSON(b, c.ID, c)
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

func (s *store) ignoreSuspect(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("suspects"))
		var c suspectCase
		if err := getJSON(b, id, &c); err != nil {
			return err
		}
		if c.Status != "pending" {
			return errors.New("该记录已处理")
		}
		c.Status, c.HandledAt = "ignored", time.Now().Unix()
		return putJSON(b, id, c)
	})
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
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	dir := s.backupDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("epay-%s.db", time.Now().In(cstZone).Format("20060102-150405.000000000"))
	tmp := filepath.Join(dir, "."+name+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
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
		_ = os.Remove(tmp)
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
