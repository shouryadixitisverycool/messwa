package main

import (
	"context"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"messwa/internal/classify"
	"messwa/internal/config"
	"messwa/internal/portal"
	"messwa/internal/repost"
)

func TestOfferText(t *testing.T) {
	base := offerDetails{Mess: "kadamba", Diet: "nonveg", Meal: "lunch", Price: "60", ShowPrice: true}
	for _, tc := range []struct {
		name string
		edit func(*offerDetails)
		want string
	}{
		// The default settings post the mess, diet, meal and price, the way people do.
		{"default", func(*offerDetails) {}, "sell kadamba non-veg lunch 60"},
		{"other day", func(o *offerDetails) { o.Day = "tmrw" }, "sell kadamba non-veg lunch 60 (tmrw)"},
		{"no price", func(o *offerDetails) { o.ShowPrice = false }, "sell kadamba non-veg lunch"},
		{"veg", func(o *offerDetails) { o.Mess, o.Diet = "palash", "veg" }, "sell palash veg lunch 60"},
		{"no diet", func(o *offerDetails) { o.Diet = "" }, "sell kadamba lunch 60"},
		{"extras", func(o *offerDetails) { o.Extras = []string{"Chicken 65", "Lassi"} }, "sell kadamba non-veg lunch 60 + extras: Chicken 65, Lassi"},
		{"extras no price other day", func(o *offerDetails) {
			o.ShowPrice, o.Day, o.Extras = false, "tmrw", []string{"Lassi"}
		}, "sell kadamba non-veg lunch (tmrw) + extras: Lassi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := base
			tc.edit(&o)
			if got := offerText(o); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOfferTextVariantsClassify(t *testing.T) {
	cfg := config.Default()
	var messes, meals []classify.Named
	for _, m := range cfg.Messes {
		messes = append(messes, classify.Named{Name: m.Name, Aliases: m.Aliases, Fuzzy: true})
	}
	for _, m := range cfg.Meals {
		meals = append(meals, classify.Named{Name: m.Name, Aliases: m.Keywords, Fuzzy: true})
	}

	seen := map[string]bool{}
	for v := range offerVariantCount {
		o := offerDetails{Mess: "kadamba", Diet: "veg", Meal: "breakfast", Price: "30", ShowPrice: true, Count: 2, Variant: v}
		text := offerText(o)
		seen[text] = true
		p := classify.Prepare(text)
		if got := classify.Kind(p); got != "sell" {
			t.Errorf("variant %d (%q): kind=%q, want sell", v, text, got)
		}
		if got := classify.Diet(p); got != "veg" {
			t.Errorf("variant %d (%q): diet=%q, want veg", v, text, got)
		}
		if price, ok := classify.Price(p); !ok || price != 30 {
			t.Errorf("variant %d (%q): price=(%d,%v), want (30,true)", v, text, price, ok)
		}
		if qty := classify.Quantity(p); qty != 2 {
			t.Errorf("variant %d (%q): qty=%d, want 2", v, text, qty)
		}
		if hits := classify.Pick(p, messes); len(hits) == 0 || hits[0].Name != "kadamba" {
			t.Errorf("variant %d (%q): mess hits=%v", v, text, hits)
		}
		if hits := classify.Pick(p, meals); len(hits) == 0 || hits[0].Name != "breakfast" {
			t.Errorf("variant %d (%q): meal hits=%v", v, text, hits)
		}
	}
	if len(seen) != offerVariantCount {
		t.Fatalf("expected %d distinct phrasings for breakfast, got %d unique: %v", offerVariantCount, len(seen), seen)
	}
	lunchSeen := map[string]bool{}
	for v := range offerVariantCount {
		text := offerText(offerDetails{Mess: "kadamba", Diet: "nonveg", Meal: "lunch", Price: "50", ShowPrice: true, Variant: v})
		lunchSeen[text] = true
		p := classify.Prepare(text)
		if classify.Kind(p) != "sell" || classify.Diet(p) != "nonveg" {
			t.Errorf("lunch variant %d (%q) misclassified", v, text)
		}
		if price, ok := classify.Price(p); !ok || price != 50 {
			t.Errorf("lunch variant %d (%q) price=(%d,%v)", v, text, price, ok)
		}
	}
	if len(lunchSeen) != offerVariantCount {
		t.Fatalf("expected %d distinct phrasings for lunch, got %d unique: %v", offerVariantCount, len(lunchSeen), lunchSeen)
	}
	// Hidden price must still produce 6 distinct phrasings and round-trip detectOfferVariant.
	for _, meal := range []string{"breakfast", "lunch"} {
		for _, showPrice := range []bool{true, false} {
			uniq := map[string]bool{}
			for v := range offerVariantCount {
				text := offerText(offerDetails{Mess: "kadamba", Diet: "veg", Meal: meal, Price: "40", ShowPrice: showPrice, Variant: v})
				uniq[text] = true
				gotV, ok := detectOfferVariant(text)
				if !ok || gotV != v {
					t.Errorf("detectOfferVariant(%q) = (%d, %v), want (%d, true)", text, gotV, ok, v)
				}
			}
			if len(uniq) != offerVariantCount {
				t.Errorf("meal=%s showPrice=%v: got %d distinct variants, want %d (%v)", meal, showPrice, len(uniq), offerVariantCount, uniq)
			}
		}
	}
	// Non-veg variant 3 uses "nv" and still classifies as nonveg; hidden price emits no stray symbols.
	nv := offerText(offerDetails{Mess: "kadamba", Diet: "nonveg", Meal: "dinner", Price: "60", ShowPrice: false, Variant: 3})
	if strings.Contains(nv, "@") || strings.Contains(nv, "/-") {
		t.Fatalf("hidden price emitted symbol: %q", nv)
	}
	if got := classify.Diet(classify.Prepare(nv)); got != "nonveg" {
		t.Fatalf("nv variant %q: diet=%q, want nonveg", nv, got)
	}
}

func TestOfferExtras(t *testing.T) {
	used := "2026-11-04T12:40:00Z"
	rows := []portal.ExtraRegistration{
		{Name: "Chicken 65", Mess: "kadamba-nonveg"},
		{Name: "Lassi", Mess: "kadamba"},
		{Name: "lassi", Mess: "kadamba"},
		{Name: "Gulab  Jamun", Mess: ""},
		{Name: "Eaten", Mess: "kadamba", AvailedAt: &used},
		{Name: "Elsewhere", Mess: "bakul"},
	}
	want := []string{"Chicken 65", "Lassi", "Gulab Jamun"}
	if got := offerExtras(rows, "kadamba"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := offerExtras(nil, "kadamba"); len(got) != 0 {
		t.Fatalf("no extras gave %q", got)
	}
}

func testSellConfig(t *testing.T, edit func(*config.Config)) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Groups = []string{"1@g.us", "2@g.us", "3@g.us"}
	if edit != nil {
		edit(cfg)
	}
	return cfg
}

func parseSellFlags(t *testing.T, args ...string) sellFlags {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	read := addSellFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return read()
}

func TestSellFlagsOnlyOverrideWhatWasPassed(t *testing.T) {
	f := parseSellFlags(t)
	if f.pickGroups() || f.postGap != nil || f.showPrice != nil || f.mentionExtras != nil || f.acceptPlainDMs != nil || f.buyers != nil ||
		f.repost != nil || f.repostMessages != nil || f.repostListings != nil || f.maxReposts != nil {
		t.Fatalf("unset flags overrode config: %+v", f)
	}
	f = parseSellFlags(t, "-group", "Mess A", "-group", "2@g.us", "-show-price=false", "-mention-extras", "-post-gap", "5s")
	if !reflect.DeepEqual([]string(f.groups), []string{"Mess A", "2@g.us"}) || *f.showPrice || !*f.mentionExtras || *f.postGap != 5*time.Second {
		t.Fatalf("flags = %+v", f)
	}
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	addSellFlags(fs)
	if err := fs.Parse([]string{"-group", " "}); err == nil {
		t.Fatal("empty -group accepted")
	}
}

func TestResolveSellSettings(t *testing.T) {
	// Defaults keep today's behaviour: no groups without -group, price shown,
	// no extras.
	s, err := resolveSellSettings(testSellConfig(t, nil), sellFlags{})
	if err != nil || len(s.Groups) != 0 || !s.ShowPrice || s.MentionExtras || s.AcceptPlainDMs || s.PostGap != 3*time.Second || s.Buyers.UnsavedOnly() {
		t.Fatalf("defaults = %+v, %v", s, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, nil), parseSellFlags(t, "-accept-plain-dms"))
	if err != nil || !s.AcceptPlainDMs {
		t.Fatalf("-accept-plain-dms = %+v, %v", s, err)
	}
	plain := func(c *config.Config) { c.Sell.AcceptPlainDMs = true }
	s, err = resolveSellSettings(testSellConfig(t, plain), sellFlags{})
	if err != nil || !s.AcceptPlainDMs {
		t.Fatalf("accept_plain_dms = %+v, %v", s, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, plain), parseSellFlags(t, "-accept-plain-dms=false"))
	if err != nil || s.AcceptPlainDMs {
		t.Fatalf("-accept-plain-dms=false over the setting = %+v, %v", s, err)
	}
	if !s.AcceptPaymentImages {
		t.Fatal("payment images refused by default")
	}
	noImages := func(c *config.Config) { c.Sell.AcceptPaymentImages = false }
	if s, err = resolveSellSettings(testSellConfig(t, noImages), sellFlags{}); err != nil || s.AcceptPaymentImages {
		t.Fatalf("accept_payment_images = false: %+v, %v", s, err)
	}
	if s, err = resolveSellSettings(testSellConfig(t, nil), parseSellFlags(t, "-accept-payment-images=false")); err != nil || s.AcceptPaymentImages {
		t.Fatalf("-accept-payment-images=false over the setting = %+v, %v", s, err)
	}
	if s, err = resolveSellSettings(testSellConfig(t, noImages), parseSellFlags(t, "-accept-payment-images")); err != nil || !s.AcceptPaymentImages {
		t.Fatalf("-accept-payment-images = %+v, %v", s, err)
	}
	if s, err = resolveSellSettings(testSellConfig(t, nil), sellFlags{}); err != nil || s.AcceptUnreadablePayments || !s.AcceptTruncatedPayments {
		t.Fatalf("unreadable or truncated payment defaults: %+v, %v", s, err)
	}
	// -assume-unreadable-payment is about WhatsApp Pay, so it sets the
	// truncated switch and leaves the screenshot one alone.
	unreadable := func(c *config.Config) { c.Sell.AcceptUnreadablePayments = true }
	if s, err = resolveSellSettings(testSellConfig(t, unreadable), parseSellFlags(t, "-assume-unreadable-payment=false")); err != nil || s.AcceptTruncatedPayments || !s.AcceptUnreadablePayments {
		t.Fatalf("-assume-unreadable-payment=false over the setting = %+v, %v", s, err)
	}
	refuse := func(c *config.Config) { c.Sell.AcceptTruncatedPayments = false }
	if s, err = resolveSellSettings(testSellConfig(t, refuse), parseSellFlags(t, "-assume-unreadable-payment")); err != nil || !s.AcceptTruncatedPayments || s.AcceptUnreadablePayments {
		t.Fatalf("-assume-unreadable-payment = %+v, %v", s, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, nil), parseSellFlags(t, "-group", "Mess A"))
	if err != nil || !reflect.DeepEqual(s.Groups, []string{"Mess A"}) {
		t.Fatalf("one -group = %+v, %v", s, err)
	}

	// Reposting is on by default, with the thresholds picked from the
	// groups' message rates; each flag overrides one setting.
	if want := (repost.Rules{On: true, Messages: 10, Listings: 3, Max: 20}); s.Repost != want {
		t.Fatalf("repost defaults = %+v", s.Repost)
	}
	s, err = resolveSellSettings(testSellConfig(t, nil), parseSellFlags(t, "-repost-messages", "0", "-max-reposts", "2"))
	if want := (repost.Rules{On: true, Messages: 0, Listings: 3, Max: 2}); err != nil || s.Repost != want {
		t.Fatalf("repost flags = %+v, %v", s.Repost, err)
	}
	quiet := func(c *config.Config) { c.Sell.Repost = false; c.Sell.RepostListings = 5 }
	s, err = resolveSellSettings(testSellConfig(t, quiet), sellFlags{})
	if err != nil || s.Repost.On || s.Repost.Listings != 5 {
		t.Fatalf("repost config = %+v, %v", s.Repost, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, quiet), parseSellFlags(t, "-repost", "-repost-listings", "2"))
	if err != nil || !s.Repost.On || s.Repost.Listings != 2 {
		t.Fatalf("-repost over repost = false: %+v, %v", s.Repost, err)
	}

	named := func(c *config.Config) {
		c.Sell.Groups = []string{"Mess A", "Mess B", "Mess A"}
		c.Sell.ShowPrice = false
		c.Sell.MentionExtras = true
		c.Sell.PostGap.Duration = 30 * time.Second
		c.Sell.Buyers = config.BuyersUnsavedOnly
	}
	s, err = resolveSellSettings(testSellConfig(t, named), sellFlags{})
	if err != nil || !reflect.DeepEqual(s.Groups, []string{"Mess A", "Mess B"}) || s.ShowPrice || !s.MentionExtras || s.PostGap != 30*time.Second || !s.Buyers.UnsavedOnly() {
		t.Fatalf("config = %+v, %v", s, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, named), parseSellFlags(t, "-group", "Test", "-show-price", "-mention-extras=false", "-post-gap", "4s", "-buyers", "anyone"))
	if err != nil || !reflect.DeepEqual(s.Groups, []string{"Test"}) || !s.ShowPrice || s.MentionExtras || s.PostGap != 4*time.Second || s.Buyers.UnsavedOnly() {
		t.Fatalf("flags over config = %+v, %v", s, err)
	}
	s, err = resolveSellSettings(testSellConfig(t, named), parseSellFlags(t, "-group-count", "3"))
	if err != nil || !reflect.DeepEqual(s.Groups, []string{"1@g.us", "2@g.us", "3@g.us"}) {
		t.Fatalf("-group-count over sell.groups = %+v, %v", s, err)
	}

	counted := func(c *config.Config) { c.Sell.GroupCount = 2 }
	s, err = resolveSellSettings(testSellConfig(t, counted), sellFlags{})
	if err != nil || !reflect.DeepEqual(s.Groups, []string{"1@g.us", "2@g.us"}) {
		t.Fatalf("group_count = %+v, %v", s, err)
	}

	for name, args := range map[string][]string{
		"both group flags": {"-group", "Mess A", "-group-count", "1"},
		"count too high":   {"-group-count", "4"},
		"count zero":       {"-group-count", "0"},
		"gap too short":    {"-group", "Mess A", "-post-gap", "1s"},
		"unknown buyers":   {"-group", "Mess A", "-buyers", "friends"},
		"negative count":   {"-group", "Mess A", "-repost-messages", "-1"},
		"too many reposts": {"-group", "Mess A", "-max-reposts", "50"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := resolveSellSettings(testSellConfig(t, nil), parseSellFlags(t, args...)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestPostOfferCopiesSpacesAndContinues(t *testing.T) {
	groups := []offerTarget{
		{JID: types.NewJID("1", types.GroupServer), Name: "one"},
		{JID: types.NewJID("2", types.GroupServer), Name: "two"},
		{JID: types.NewJID("3", types.GroupServer), Name: "three"},
	}
	var sentAt []time.Time
	post := func(_ context.Context, g offerTarget) (postedOffer, error) {
		sentAt = append(sentAt, time.Now())
		if g.Name == "two" {
			return postedOffer{}, errors.New("uncertain")
		}
		return postedOffer{Chat: g.JID, GroupName: g.Name, ID: "id-" + g.Name}, nil
	}
	var announced []string
	gap := 20 * time.Millisecond
	copies, err := postOfferCopies(t.Context(), groups, gap, post, func(p postedOffer) { announced = append(announced, p.ID) })
	if err == nil || !strings.Contains(err.Error(), "two") {
		t.Fatalf("failed copy not reported: %v", err)
	}
	if len(copies) != 2 || copies[0].ID != "id-one" || copies[1].ID != "id-three" || copies[1].Chat != groups[2].JID {
		t.Fatalf("copies = %+v", copies)
	}
	if !reflect.DeepEqual(announced, []string{"id-one", "id-three"}) {
		t.Fatalf("announced = %v", announced)
	}
	for i := 1; i < len(sentAt); i++ {
		if sentAt[i].Sub(sentAt[i-1]) < gap {
			t.Fatalf("copies %d and %d only %s apart", i-1, i, sentAt[i].Sub(sentAt[i-1]))
		}
	}
}

func TestPostOfferCopiesStopsWhenSold(t *testing.T) {
	groups := []offerTarget{{Name: "one"}, {Name: "two"}}
	ctx, cancel := context.WithCancel(t.Context())
	sent := 0
	copies, err := postOfferCopies(ctx, groups, time.Hour, func(context.Context, offerTarget) (postedOffer, error) {
		sent++
		cancel()
		return postedOffer{ID: "first"}, nil
	}, nil)
	if err != nil || sent != 1 || len(copies) != 1 {
		t.Fatalf("sent %d copies after the sale: %v %v", sent, copies, err)
	}
}

func TestRepliesToAnyCopyShareOneQueue(t *testing.T) {
	postedAt := time.Unix(1793900000, 0)
	groupA := types.NewJID("111", types.GroupServer)
	groupB := types.NewJID("222", types.GroupServer)
	o := &groupOffer{copies: []postedOffer{
		{Chat: groupA, ID: "offer-a", At: postedAt},
		{Chat: groupB, ID: "offer-b", At: postedAt.Add(15 * time.Second)},
	}}
	reply := func(group types.JID, id string, at time.Time) *events.Message {
		return &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: types.NewJID("456", types.DefaultUserServer)}, Timestamp: at},
			Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:        proto.String("interested"),
				ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String(id), RemoteJID: proto.String(group.String())},
			}},
		}
	}
	if !o.matches(reply(groupA, "offer-a", postedAt.Add(time.Second))) || !o.matches(reply(groupB, "offer-b", postedAt.Add(16*time.Second))) {
		t.Fatal("reply to a copy did not match")
	}
	for name, e := range map[string]*events.Message{
		"copy id in the wrong group": reply(groupA, "offer-b", postedAt.Add(16*time.Second)),
		"before that copy":           reply(groupB, "offer-b", postedAt.Add(time.Second)),
		"unknown post":               reply(groupA, "other", postedAt.Add(time.Second)),
	} {
		if o.matches(e) {
			t.Errorf("%s matched", name)
		}
	}

	// One buyer replying to both copies gets one turn.
	q := offerQueue{seen: make(map[types.JID]bool), ready: make(chan struct{}, 1)}
	buyer := types.NewJID("456", types.DefaultUserServer)
	q.add(buyer)
	q.add(buyer)
	if peer, err := q.next(t.Context()); err != nil || peer != buyer {
		t.Fatalf("first buyer = %v, %v", peer, err)
	}
	if waiting := q.closeAndDrain(); len(waiting) != 0 {
		t.Fatalf("buyer queued twice: %v", waiting)
	}
}
