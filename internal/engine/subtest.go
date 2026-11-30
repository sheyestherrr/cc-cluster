package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sheyestherrr/cc-cluster/internal/model"
	"github.com/sheyestherrr/cc-cluster/internal/subscription"
)

// DefaultSubTestEvery 是定期测试订阅节点的默认间隔。
const DefaultSubTestEvery = time.Hour

// MinSubTestEvery 是定期测试订阅节点的最短间隔：每次测试都经各节点访问测试地址，计入节点的流量。
const MinSubTestEvery = 30 * time.Minute

// subTestExitEvery 是定期测试时经同一个节点取出口的最短间隔。出口很少变化，每天至多取一次，减少约一半的流量。
const subTestExitEvery = 24 * time.Hour

// SubTestEvery 返回定期测试订阅节点的间隔；0 表示关闭。每次从数据目录读取：网页运行期间可以改这个设置。
func (e *Engine) SubTestEvery() time.Duration {
	c, err := e.st.Cluster()
	if err != nil {
		c = e.cl
	}
	if c.SubTestEveryMin == nil {
		return DefaultSubTestEvery
	}
	return time.Duration(*c.SubTestEveryMin) * time.Minute
}

// SetSubTestEvery 设置定期测试订阅节点的间隔；0 表示关闭。
func (e *Engine) SetSubTestEvery(every time.Duration) (err error) {
	defer func() { e.record("cluster.sub-test", "", err, "every="+SubTestEveryText(every)) }()
	switch {
	case every < 0:
		return errors.New("间隔不能为负数")
	case every > 0 && every < MinSubTestEvery:
		return fmt.Errorf("间隔不能短于 %d 分钟", int(MinSubTestEvery/time.Minute))
	}
	unlock, err := e.st.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	c, err := e.st.Cluster()
	if err != nil {
		return err
	}
	m := int(every / time.Minute)
	c.SubTestEveryMin = &m
	return e.st.SaveCluster(c)
}

// SubTestEveryText 返回定期测试间隔的显示文本。
func SubTestEveryText(every time.Duration) string {
	if every <= 0 {
		return "关闭"
	}
	return everyText(every)
}

// TestDueSub 定期测试订阅节点：在到了时间的订阅中选上次测试最早的一个，测试其全部节点的延迟，返回该订阅的 ID（没有到时间的为空）。
// 每次至多测试一个订阅，测试分散到持续检测的各轮中，一轮不会因为订阅多而耗时过长。
// 出口每个节点每天至多取一次（subTestExitEvery）。
//
// tried 记录各订阅上次尝试的时间，由调用方在各轮之间保留：测试失败时订阅的测试时间不变，
// 由它保证下一个间隔之后再试。成功时不写操作记录（结果随订阅保存，可用个数另记历史），失败时写一条。
func (e *Engine) TestDueSub(ctx context.Context, tried map[string]time.Time) (string, error) {
	every := e.SubTestEvery()
	if every <= 0 {
		return "", nil
	}
	subs, err := e.st.Subs()
	if err != nil {
		return "", err
	}
	now := time.Now()
	pick, oldest := "", time.Time{}
	for _, s := range subs {
		// 停用的订阅不参加定期测试。
		if s.Off || !hasLines(s) {
			continue
		}
		last := s.TestedAt
		if t := tried[s.ID]; t.After(last) {
			last = t
		}
		if now.Sub(last) < every {
			continue
		}
		if pick == "" || last.Before(oldest) {
			pick, oldest = s.ID, last
		}
	}
	if pick == "" {
		return "", nil
	}
	tried[pick] = now
	if _, err := e.subTest(ctx, pick, DelayOptions{KeepExitFor: subTestExitEvery}); err != nil {
		e.record("sub.test", pick, err, "定期测试")
		return pick, err
	}
	return pick, nil
}

// hasLines 报告订阅中有没有提示项以外的节点。
func hasLines(s model.Subscription) bool {
	for _, p := range s.Proxies {
		if !subscription.IsInfoName(p.Name) {
			return true
		}
	}
	return false
}
