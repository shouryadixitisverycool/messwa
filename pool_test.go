package main

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"messwa/internal/store"
)

// poolMessages are the offer posts, edits and reactions sent to the group,
// by kind.
func poolMessages(f *sellFixture) (posts, edits, reactions []sentMessage) {
	for _, m := range sentTo(f.conn.messages(), f.group) {
		switch {
		case m.edited != "":
			edits = append(edits, m)
		case m.reaction != "":
			reactions = append(reactions, m)
		default:
			posts = append(posts, m)
		}
	}
	return
}

func TestPoolPostsOnceAndRoutesByFloor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// The market says 45, so the bot holds at 45 within the pool's
		// range.
		m := f.negotiatingManager(ctx, 45)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 40, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// One post, edited to show both meals at the average max price.
		posts, edits, _ := poolMessages(f)
		if len(posts) != 1 || posts[0].text != "sell bakul non-veg lunch 60" {
			t.Fatalf("posts = %+v", posts)
		}
		if len(edits) != 1 || edits[0].edited != posts[0].id || edits[0].text != "sell bakul non-veg lunch x2 55" {
			t.Fatalf("edits = %+v", edits)
		}
		if offers, _ := f.st.SellTaskOffers(ctx, second); len(offers) != 0 {
			t.Fatalf("the second task posted: %+v", offers)
		}

		// A buyer offers 45: under the first task's floor, within the
		// second's. The bot agrees, and the second task asks them to pay.
		f.conn.emit(f.reply(buyerA, "45?"))
		settle()
		toA := texts(sentTo(f.conn.messages(), buyerA))
		if len(toA) != 3 || toA[0] != "ok 45" {
			t.Fatalf("A got %q", toA)
		}
		if b := buyerState(t, f, first, buyerA); b.State != store.BuyerMoved {
			t.Fatalf("A in the first task = %+v", b)
		}
		if b := buyerState(t, f, second, buyerA); b.State != store.BuyerOffered || b.Amount != "45.00" {
			t.Fatalf("A in the second task = %+v", b)
		}
		f.conn.emit(paymentOf(buyerA, "pay-a", "45.00", time.Now()))
		synctest.Wait()
		if toA = texts(sentTo(f.conn.messages(), buyerA)); toA[len(toA)-1] != "[QR]" {
			t.Fatalf("A got %q", toA)
		}
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task is %s (%s)", task.State, task.Detail)
		}
		if task := f.task(first); task.State != store.TaskActive {
			t.Fatalf("first task is %s (%s)", task.State, task.Detail)
		}

		// One meal left: the post goes back to the first task's price, and
		// nothing is ticked yet.
		posts, edits, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 0 || edits[len(edits)-1].text != "sell bakul non-veg lunch 60" {
			t.Fatalf("posts = %+v, edits = %+v, reactions = %+v", posts, edits, reactions)
		}

		// The first task sells at its own floor, and the post gets ✅.
		f.conn.emit(f.reply(buyerB, "50?"))
		settle()
		f.conn.emit(paymentOf(buyerB, "pay-b", "50.00", time.Now()))
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task is %s (%s)", task.State, task.Detail)
		}
		if d, _, _ := f.st.TaskDelivery(ctx, first); d == nil || d.Amount != "50.00" || d.Peer != buyerB.String() {
			t.Fatalf("first delivery = %+v", d)
		}
		_, _, reactions = poolMessages(f)
		if len(reactions) != 1 || reactions[0].reaction != soldReaction || reactions[0].target != posts[0].id {
			t.Fatalf("reactions = %+v", reactions)
		}
	})
}

func TestPoolPassesBuyersWhenTheLeaderSells(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 0)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// B asks and hears the price; A pays it straight away.
		f.conn.emit(f.reply(buyerB, "price?"))
		settle()
		f.conn.emit(f.reply(buyerA, "60"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-a", "60.00", time.Now()))
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task is %s (%s)", task.State, task.Detail)
		}

		// B isn't told it sold: the second task takes over the haggle and
		// the post, which now offers one meal.
		toB := texts(sentTo(f.conn.messages(), buyerB))
		if len(toB) != 1 || toB[0] != "60" {
			t.Fatalf("B got %q", toB)
		}
		if b := buyerState(t, f, second, buyerB); b.State != store.BuyerNegotiating || b.BotMsgs != 1 {
			t.Fatalf("B in the second task = %+v", b)
		}
		posts, edits, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 0 || edits[len(edits)-1].text != "sell bakul non-veg lunch 60" {
			t.Fatalf("posts = %+v, edits = %+v, reactions = %+v", posts, edits, reactions)
		}

		f.conn.emit(dm(buyerB, "ok 60"))
		settle()
		f.conn.emit(paymentOf(buyerB, "pay-b", "60.00", time.Now()))
		synctest.Wait()
		if toB = texts(sentTo(f.conn.messages(), buyerB)); toB[len(toB)-1] != "[QR]" {
			t.Fatalf("B got %q", toB)
		}
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task is %s (%s)", task.State, task.Detail)
		}
		if _, _, reactions = poolMessages(f); len(reactions) != 1 || reactions[0].target != posts[0].id {
			t.Fatalf("reactions = %+v", reactions)
		}
	})
}

func TestPoolPrices(t *testing.T) {
	task := func(lo, hi int64) store.SellTask { return store.SellTask{MinPaise: lo * 100, MaxPaise: hi * 100} }
	for _, c := range []struct {
		tasks     []store.SellTask
		floor, at int64
	}{
		{[]store.SellTask{task(50, 57)}, 50, 57},
		{[]store.SellTask{task(50, 60), task(40, 50)}, 40, 55},
		{[]store.SellTask{task(50, 55), task(50, 60)}, 50, 60}, // 57.5 rounds to 60
		{[]store.SellTask{task(60, 65), task(30, 35)}, 30, 50},
	} {
		floor, ask := poolPrices(c.tasks)
		if floor != c.floor*100 || ask != c.at*100 {
			t.Errorf("poolPrices(%+v) = %d, %d; want %d, %d", c.tasks, floor, ask, c.floor*100, c.at*100)
		}
	}
}

func TestPoolCancelledLeaderHandsOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 0)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "price?"))
		settle()

		// Cancelling with revoke keeps the post: the second task still
		// sells with it, and takes the buyer.
		if err := m.Cancel(ctx, first, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, msg := range sentTo(f.conn.messages(), f.group) {
			if msg.revoked != "" {
				t.Fatalf("the shared post was deleted: %+v", msg)
			}
		}
		if b := buyerState(t, f, second, buyerA); b.State != store.BuyerNegotiating {
			t.Fatalf("A in the second task = %+v", b)
		}
		// A reply to the first task's post now reaches the second task.
		f.conn.emit(f.reply(buyerB, "price?"))
		settle()
		if b := buyerState(t, f, second, buyerB); b.State != store.BuyerNegotiating {
			t.Fatalf("B in the second task = %+v", b)
		}
		if posts, _, _ := poolMessages(f); len(posts) != 1 {
			t.Fatalf("posts = %+v", posts)
		}

		// The last task cancelled with revoke deletes the post.
		if err := m.Cancel(ctx, second, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		revoked := 0
		for _, msg := range sentTo(f.conn.messages(), f.group) {
			if msg.revoked != "" {
				revoked++
			}
		}
		if revoked != 1 {
			t.Fatalf("revoked %d posts, want the one shared post", revoked)
		}
	})
}

func TestPoolResumesWithOnePost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		run, stop := context.WithCancel(t.Context())
		m := f.negotiatingManager(run, 0)
		first, err := m.Start(run, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := m.Start(run, 0, f.date, "lunch#2", 40, 50, ""); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		stop()
		synctest.Wait()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m2 := f.negotiatingManager(ctx, 0)
		if err := m2.Resume(ctx, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if posts, _, _ := poolMessages(f); len(posts) != 1 {
			t.Fatalf("posts after the restart = %+v", posts)
		}
		f.conn.emit(f.reply(buyerA, "price?"))
		settle()
		if b := buyerState(t, f, first, buyerA); b.State != store.BuyerNegotiating {
			t.Fatalf("A = %+v", b)
		}
		// The leader opens at the pool's average.
		if got := texts(sentTo(f.conn.messages(), buyerA)); len(got) != 1 || got[0] != "55" {
			t.Fatalf("A got %q", got)
		}
	})
}

// A quote supported only by a cheaper task cannot sell a more expensive
// meal after that task leaves the pool.
func TestPoolQuoteDoesNotUndercutRemainingSeller(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 40)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 30, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "30?"))
		settle()
		if got := texts(sentTo(f.conn.messages(), buyerA)); len(got) != 1 || got[0] != "how about 45" {
			t.Fatalf("A got %q", got)
		}
		if err := m.Cancel(ctx, second, false); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(dm(buyerA, "ok"))
		settle()
		if b := buyerState(t, f, first, buyerA); b.State != store.BuyerParked || b.Amount != "" {
			t.Fatalf("A = %+v", b)
		}
		if task := f.task(first); task.State != store.TaskActive {
			t.Fatalf("task = %+v", task)
		}
		if d, _, err := f.st.TaskDelivery(ctx, first); err != nil || d != nil {
			t.Fatalf("delivery = %+v, %v", d, err)
		}
	})
}

func TestPoolMarksPostsSoldWhenRemainingMealExpires(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		// Lunch ends at 09:00 UTC. Start near the end so the last meal
		// expires shortly after the cheaper one sells.
		time.Sleep(time.Until(time.Date(2026, 11, 11, 8, 59, 0, 0, time.UTC)))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 45)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 40, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		f.conn.emit(f.reply(buyerA, "45?"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-a", "45.00", time.Now()))
		synctest.Wait()
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task = %+v", task)
		}
		if _, _, reactions := poolMessages(f); len(reactions) != 0 {
			t.Fatalf("the pool still has a meal: %+v", reactions)
		}
		time.Sleep(time.Until(f.task(first).EndsAt) + time.Second)
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskExpired {
			t.Fatalf("first task = %+v", task)
		}
		posts, _, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 1 || reactions[0].target != posts[0].id || reactions[0].reaction != soldReaction {
			t.Fatalf("posts = %+v, reactions = %+v", posts, reactions)
		}
	})
}

func TestPoolStaysOpenWhileOneMealFreeThenPausesWhenFull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 0)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// A reserves the first meal; the second meal is still free, so B can
		// immediately agree and reserve the second meal too.
		f.conn.emit(f.reply(buyerA, "60"))
		settle()
		if a := buyerState(t, f, first, buyerA); a.State != store.BuyerOffered {
			t.Fatalf("A in first = %+v", a)
		}
		f.conn.emit(f.reply(buyerB, "60"))
		settle()
		if b := buyerState(t, f, second, buyerB); b.State != store.BuyerOffered {
			t.Fatalf("B in second = %+v", b)
		}

		// Both meals are now reserved: C stays paused silently.
		f.conn.emit(f.reply(buyerC, "price?"))
		settle()
		if toC := texts(sentTo(f.conn.messages(), buyerC)); len(toC) != 0 {
			t.Fatalf("C got %q while every meal in the pool was reserved", toC)
		}

		// A pays for the first meal; the second is still reserved by B, so C
		// stays paused when moved over to the second task.
		f.conn.emit(paymentOf(buyerA, "pay-a", "60.00", time.Now()))
		synctest.Wait()
		if toC := texts(sentTo(f.conn.messages(), buyerC)); len(toC) != 0 {
			t.Fatalf("C got %q while B still held the remaining meal", toC)
		}

		// B lets their turn lapse; C wakes up on the second task and hears 60.
		time.Sleep(payTurn + payGrace + time.Second)
		settle()
		if toC := texts(sentTo(f.conn.messages(), buyerC)); len(toC) != 1 || toC[0] != "60" {
			t.Fatalf("C got %q after B's turn lapsed", toC)
		}
	})
}

// TestTickPoolAfterDeletedSaleSkipsPriorPostsAndScalesTimeout covers the
// 4 Dec dinner failure: an earlier sale on the same slot was deleted leaving
// 4 already-reacted offer_posts behind, and each large-group reaction takes
// ~18s. The second sale must skip the earlier reacted posts, refresh group
// info before reacting, and finish all 4 of its own reactions past 60s.
func TestTickPoolAfterDeletedSaleSkipsPriorPostsAndScalesTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		groups := []types.JID{
			f.group,
			types.NewJID("120363000000000002", types.GroupServer),
			types.NewJID("120363000000000003", types.GroupServer),
			types.NewJID("120363000000000004", types.GroupServer),
		}
		f.cfg.Groups = nil
		f.conn.groups = nil
		for _, g := range groups {
			f.cfg.Groups = append(f.cfg.Groups, g.String())
			f.conn.groups = append(f.conn.groups, &types.GroupInfo{JID: g, GroupName: types.GroupName{Name: "group-" + g.User}})
		}
		f.cfg.Sell.Groups = append([]string(nil), f.cfg.Groups...)
		f.cfg.Sell.PostGap.Duration = 0

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)
		// Simulate large-group reaction fanout (~18s each, 72s for 4 groups).
		rawSend := m.send
		m.send = func(sctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
			if msg.GetReactionMessage() != nil {
				timer := time.NewTimer(18 * time.Second)
				select {
				case <-timer.C:
				case <-sctx.Done():
					timer.Stop()
					return whatsmeow.SendResponse{}, sctx.Err()
				}
			}
			return rawSend(sctx, to, msg, extra...)
		}

		// Task 1 sells and ticks all 4 groups, then the sale is deleted.
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		firstOffers, err := f.st.SellTaskOffers(ctx, first)
		if err != nil || len(firstOffers) != 4 {
			t.Fatalf("first offers = %+v, %v; want 4", firstOffers, err)
		}
		f.conn.emit(f.reply(buyerA, "want"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-1", "50.00", time.Now()))
		synctest.Wait()
		time.Sleep(80 * time.Second)
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task = %+v", task)
		}
		if _, err := f.st.DeleteSale(ctx, f.date, "lunch", time.Now()); err != nil {
			t.Fatal(err)
		}

		// Task 2 posts to all 4 groups on the same slot and sells.
		second, err := m.Start(ctx, 0, f.date, "lunch", 50, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		secondOffers, err := f.st.SellTaskOffers(ctx, second)
		if err != nil || len(secondOffers) != 4 {
			t.Fatalf("second offers = %+v, %v; want 4", secondOffers, err)
		}
		secondGroup, err := types.ParseJID(secondOffers[0].Group)
		if err != nil {
			t.Fatal(err)
		}
		f.conn.mu.Lock()
		beforeInfo := len(f.conn.infoAsked)
		f.conn.mu.Unlock()

		f.conn.emit(replyToMsg(buyerB, secondGroup, secondOffers[0].ID, "want"))
		settle()
		f.conn.emit(paymentOf(buyerB, "pay-2", "50.00", time.Now()))
		synctest.Wait()
		time.Sleep(80 * time.Second)
		synctest.Wait()
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task = %+v", task)
		}

		// Only 8 reactions total (4 for task 1 + 4 for task 2): none of task 1's
		// posts were re-reacted, and all 4 of task 2's posts succeeded past 60s.
		got := map[string]int{}
		for _, msg := range f.conn.messages() {
			if msg.reaction == soldReaction {
				got[msg.target]++
			}
		}
		for _, o := range firstOffers {
			if got[o.ID] != 1 {
				t.Errorf("first task post %s got %d reactions, want 1", o.ID, got[o.ID])
			}
		}
		for _, o := range secondOffers {
			if got[o.ID] != 1 {
				t.Errorf("second task post %s got %d reactions, want 1", o.ID, got[o.ID])
			}
		}
		posts, err := f.st.OfferPosts(ctx, f.date, "lunch")
		if err != nil || len(posts) != 8 {
			t.Fatalf("offer_posts = %d, %v; want 8", len(posts), err)
		}
		for _, p := range posts {
			if p.ReactedAt.IsZero() {
				t.Errorf("offer_post %s still has zero reacted_at", p.ID)
			}
		}
		f.conn.mu.Lock()
		refreshed := append([]types.JID(nil), f.conn.infoAsked[beforeInfo:]...)
		f.conn.mu.Unlock()
		refreshedSet := map[types.JID]int{}
		for _, g := range refreshed {
			refreshedSet[g]++
		}
		for _, g := range groups {
			if refreshedSet[g] != 1 {
				t.Errorf("group %s refreshed %d times during second sale's reactions, want 1", g, refreshedSet[g])
			}
		}
	})
}

func TestPoolTicksSoldPostWhenRemainingMealCancelled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 50)
		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// First task sells; its post stays unticked while second still sells.
		f.conn.emit(f.reply(buyerA, "60"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-a", "60.00", time.Now()))
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task = %+v", task)
		}
		if _, _, reactions := poolMessages(f); len(reactions) != 0 {
			t.Fatalf("reacted while second meal still active: %+v", reactions)
		}

		// Cancelling the second task with revoke must still tick the first task's sold post.
		if err := m.Cancel(ctx, second, true); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		posts, _, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 1 || reactions[0].target != posts[0].id || reactions[0].reaction != soldReaction {
			t.Fatalf("posts = %+v, reactions = %+v; want 1 ✅ on the sold post", posts, reactions)
		}
	})
}

// TestPoolFollowerSoldThenLeaderCancelledWithRevokeTicksSharedPost covers the
// mirror order: the leader owns the shared post, a cheaper follower sells
// through it, and then the leader is cancelled with revoke=true. Cancel must
// return without blocking on slow reaction fanout, keep the shared post alive
// (not revoke it), tick it ✅, and record EventTicked on the sold follower.
func TestPoolFollowerSoldThenLeaderCancelledWithRevokeTicksSharedPost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 45)
		rawSend := m.send
		m.send = func(sctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
			if msg.GetReactionMessage() != nil {
				timer := time.NewTimer(20 * time.Second)
				select {
				case <-timer.C:
				case <-sctx.Done():
					timer.Stop()
					return whatsmeow.SendResponse{}, sctx.Err()
				}
			}
			return rawSend(sctx, to, msg, extra...)
		}

		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 40, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Cheaper follower sells through the leader's shared post.
		f.conn.emit(f.reply(buyerA, "45?"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-a", "45.00", time.Now()))
		synctest.Wait()
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task = %+v", task)
		}

		// Cancel the leader with revoke=true using a tight request context:
		// Cancel must return promptly without waiting for the 20s reaction.
		cancelCtx, stopCancel := context.WithTimeout(ctx, 5*time.Second)
		defer stopCancel()
		if err := m.Cancel(cancelCtx, first, true); err != nil {
			t.Fatalf("Cancel blocked or failed: %v", err)
		}
		synctest.Wait()
		time.Sleep(25 * time.Second)
		synctest.Wait()

		for _, msg := range f.conn.messages() {
			if msg.revoked != "" {
				t.Fatalf("shared post was revoked instead of ticked: %+v", msg)
			}
		}
		posts, _, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 1 || reactions[0].target != posts[0].id || reactions[0].reaction != soldReaction {
			t.Fatalf("posts = %+v, reactions = %+v; want 1 ✅ on the shared post", posts, reactions)
		}
		events, err := f.st.SellTaskEvents(ctx, second)
		if err != nil {
			t.Fatal(err)
		}
		ticked := int64(0)
		for _, e := range events {
			if e.Kind == store.EventTicked {
				ticked += e.N
			}
		}
		if ticked != 1 {
			t.Errorf("sold task ticked events = %d, want 1", ticked)
		}
	})
}

// TestPoolConcurrentEndDoesNotDoubleReact checks that when two remaining tasks
// in a pool expire simultaneously after a third sold, tickPool serializes and
// sends only one ✅ reaction per post.
func TestPoolConcurrentEndDoesNotDoubleReact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		time.Sleep(time.Until(time.Date(2026, 11, 11, 8, 59, 0, 0, time.UTC)))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.negotiatingManager(ctx, 45)
		rawSend := m.send
		m.send = func(sctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
			if msg.GetReactionMessage() != nil {
				timer := time.NewTimer(15 * time.Second)
				select {
				case <-timer.C:
				case <-sctx.Done():
					timer.Stop()
					return whatsmeow.SendResponse{}, sctx.Err()
				}
			}
			return rawSend(sctx, to, msg, extra...)
		}

		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second, err := m.Start(ctx, 0, f.date, "lunch#2", 40, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		third, err := m.Start(ctx, 0, f.date, "lunch#3", 50, 60, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Cheapest task sells; first and third stay active until lunch ends.
		f.conn.emit(f.reply(buyerA, "45?"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-a", "45.00", time.Now()))
		synctest.Wait()
		if task := f.task(second); task.State != store.TaskSold {
			t.Fatalf("second task = %+v", task)
		}

		// First and third expire at the exact same deadline.
		time.Sleep(time.Until(f.task(first).EndsAt) + 20*time.Second)
		synctest.Wait()
		if f.task(first).State != store.TaskExpired || f.task(third).State != store.TaskExpired {
			t.Fatalf("states = %s, %s; want both expired", f.task(first).State, f.task(third).State)
		}
		posts, _, reactions := poolMessages(f)
		if len(posts) != 1 || len(reactions) != 1 || reactions[0].target != posts[0].id || reactions[0].reaction != soldReaction {
			t.Fatalf("posts = %+v, reactions = %+v; want exactly 1 ✅ reaction", posts, reactions)
		}
	})
}

// TestTickPoolQueuedDoesNotReactToLaterSale checks that if a sale's tickPool
// waits on the per-slot semaphore while the user deletes that sale and starts
// a new task on the same slot, the queued tick only reacts to the completed
// sale's posts and leaves the new, unsold offer unticked.
func TestTickPoolQueuedDoesNotReactToLaterSale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.db")
	synctest.Test(t, func(t *testing.T) {
		f := newSellFixture(t, path)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := f.manager(ctx)

		// Hold the per-slot tick semaphore as if an earlier tick were in flight.
		lk := m.poolTickLock(f.date, "lunch")
		lk <- struct{}{}

		first, err := m.Start(ctx, 0, f.date, "lunch", 50, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		firstOffer := f.offerID()
		f.conn.emit(f.reply(buyerA, "want"))
		settle()
		f.conn.emit(paymentOf(buyerA, "pay-1", "50.00", time.Now()))
		synctest.Wait()
		if task := f.task(first); task.State != store.TaskSold {
			t.Fatalf("first task = %+v", task)
		}

		// Delete the completed sale and start a fresh unsold task on the same slot
		// before the queued tick acquires the semaphore.
		if _, err := f.st.DeleteSale(ctx, f.date, "lunch", time.Now()); err != nil {
			t.Fatal(err)
		}
		second, err := m.Start(ctx, 0, f.date, "lunch", 50, 50, "")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		secondOffers, err := f.st.SellTaskOffers(ctx, second)
		if err != nil || len(secondOffers) != 1 {
			t.Fatalf("second offers = %+v, %v; want 1", secondOffers, err)
		}
		secondOffer := secondOffers[0].ID

		// Release the semaphore and let the queued tick run.
		<-lk
		synctest.Wait()

		got := map[string]int{}
		for _, msg := range f.conn.messages() {
			if msg.reaction == soldReaction {
				got[msg.target]++
			}
		}
		if got[firstOffer] != 1 {
			t.Errorf("first (sold) offer %s got %d reactions, want 1", firstOffer, got[firstOffer])
		}
		if got[secondOffer] != 0 {
			t.Errorf("second (unsold) offer %s got %d reactions, want 0", secondOffer, got[secondOffer])
		}
		posts, err := f.st.OfferPosts(ctx, f.date, "lunch")
		if err != nil || len(posts) != 2 {
			t.Fatalf("offer_posts = %+v, %v; want 2", posts, err)
		}
		for _, p := range posts {
			if p.ID == firstOffer && p.ReactedAt.IsZero() {
				t.Errorf("first offer %s was not marked reacted", p.ID)
			}
			if p.ID == secondOffer && !p.ReactedAt.IsZero() {
				t.Errorf("second (unsold) offer %s was marked reacted at %v", p.ID, p.ReactedAt)
			}
		}
	})
}

func replyToMsg(from, group types.JID, offerID, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: from, Sender: from},
			ID:            "reply-" + offerID,
			Timestamp:     time.Now(),
		},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        proto.String(text),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String(offerID), RemoteJID: proto.String(group.String())},
		}},
	}
}
