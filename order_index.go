package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	errAmbiguous   = errors.New("旧订单号对应多个商户，请核对平台单号后认领")
	errPaymentUsed = errors.New("该爱发电交易已入账，不能重复认领")
	errAlreadyPaid = errors.New("该订单已由其他交易支付，请核实重复付款")
)

// 旧库只在首次升级时回填。索引与原始记录共用写事务，不改动历史订单和流水。
func initOrderIndexes(tx *bolt.Tx) error {
	names := []string{"by_trade", "by_payment", "by_afdian", "unpaid", "notify_due"}
	if tx.Bucket([]byte("by_trade")) != nil {
		for _, name := range names {
			if tx.Bucket([]byte(name)) == nil {
				return fmt.Errorf("订单索引不完整：%s", name)
			}
		}
		return nil
	}
	for _, name := range names {
		if _, err := tx.CreateBucket([]byte(name)); err != nil {
			return err
		}
	}
	return tx.Bucket([]byte("orders")).ForEach(func(k, v []byte) error {
		var o order
		if err := json.Unmarshal(v, &o); err != nil {
			return err
		}
		if string(k) != orderKey(o.PID, o.OutTradeNo) {
			return fmt.Errorf("订单主键不匹配 %q", k)
		}
		return indexOrder(tx, k, o, true)
	})
}

func indexOrder(tx *bolt.Tx, k []byte, o order, migrating bool) error {
	for _, item := range []struct{ name, id string }{
		{"by_trade", o.TradeNo}, {"by_payment", o.paymentRef()}, {"by_afdian", o.AfdianTradeNo},
	} {
		if item.name == "by_afdian" && (!o.Paid || item.id == "") {
			continue
		}
		b := tx.Bucket([]byte(item.name))
		ref := []byte(item.id)
		value := k
		if b.Get(ref) != nil {
			if !migrating || item.name == "by_trade" {
				return fmt.Errorf("订单索引冲突 %s", item.name)
			}
			// 空值标记历史冲突。绝不按遍历顺序猜测归属。
			value = []byte{}
		}
		if err := b.Put(ref, value); err != nil {
			return err
		}
	}
	if !o.Paid {
		return tx.Bucket([]byte("unpaid")).Put(k, []byte(o.paymentRef()))
	}
	if o.NotifyState == "pending" {
		return tx.Bucket([]byte("notify_due")).Put(dueKey(o), k)
	}
	return nil
}

func (s *store) indexedOrder(index, id string) (o order, err error) {
	err = s.db.View(func(tx *bolt.Tx) error {
		k := tx.Bucket([]byte(index)).Get([]byte(id))
		if k == nil {
			return errNotFound
		}
		if len(k) == 0 {
			return errAmbiguous
		}
		return getJSON(tx.Bucket([]byte("orders")), string(k), &o)
	})
	return
}

func (s *store) orderByTradeNo(tradeNo string) (order, error) {
	return s.indexedOrder("by_trade", tradeNo)
}

func (s *store) orderByPaymentRef(ref string) (order, error) {
	return s.indexedOrder("by_payment", ref)
}

func (s *store) pendingRefs() (map[string]bool, error) {
	refs := make(map[string]bool)
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("unpaid")).ForEach(func(_, v []byte) error { refs[string(v)] = true; return nil })
	})
	return refs, err
}

func dueKey(o order) []byte {
	return []byte(fmt.Sprintf("%020d|%s", o.NextNotify, o.TradeNo))
}

func (s *store) dueOrders(now int64) ([]order, error) {
	var out []order
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte("notify_due")).Cursor()
		end := []byte(fmt.Sprintf("%020d", now+1))
		for k, v := c.First(); k != nil && bytes.Compare(k, end) < 0; k, v = c.Next() {
			var o order
			if err := getJSON(tx.Bucket([]byte("orders")), string(v), &o); err != nil {
				return err
			}
			if o.Paid && o.NotifyState == "pending" && o.NextNotify <= now {
				out = append(out, o)
			}
		}
		return nil
	})
	return out, err
}

// 通知只改本次投递相关字段，重试计划和日志一起提交。
func (s *store) finishNotify(sent order, state, message string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		orders := tx.Bucket([]byte("orders"))
		queue := tx.Bucket([]byte("notify_due"))
		key := orderKey(sent.PID, sent.OutTradeNo)
		var o order
		if err := getJSON(orders, key, &o); err != nil {
			return err
		}
		if !o.Paid || o.NotifyState != "pending" || o.NotifyTries != sent.NotifyTries {
			return nil
		}
		if err := queue.Delete(dueKey(o)); err != nil {
			return err
		}
		now := time.Now().Unix()
		o.NotifyState = state
		o.NotifyTries++
		o.NextNotify = 0
		if state == "pending" {
			o.NextNotify = now + backoff(o.NotifyTries)
			if err := queue.Put(dueKey(o), []byte(key)); err != nil {
				return err
			}
		}
		if err := putJSON(orders, key, o); err != nil {
			return err
		}
		l := notifyLog{ID: newID(), PID: o.PID, TradeNo: o.TradeNo, OrderNo: o.OutTradeNo, URL: o.NotifyURL, Result: message, CreatedAt: now}
		return putJSON(tx.Bucket([]byte("notifylogs")), l.ID, l)
	})
}

func (s *store) merchantOrders(pid string) ([]order, error) {
	var out []order
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte("orders")).Cursor()
		prefix := []byte(pid + "|")
		for k, v := c.Seek(prefix); bytes.HasPrefix(k, prefix); k, v = c.Next() {
			var o order
			if err := json.Unmarshal(v, &o); err != nil {
				return err
			}
			if o.PID == pid {
				out = append(out, o)
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, err
}
