'use strict';

// The walkthroughs' script: which stops each tour makes and where the card
// goes. It touches no DOM, so tour_test.cjs runs it in node. tour.js draws
// them.
//
// "welcome" runs once for a new account, starting on Home, and ends on the
// ? button. Each other tour is a page's help, named by the page's
// data-page, and the ? button in the top bar starts it. "buy" also runs on
// its own the first time an account opens the Buy tab (AUTO_TOURS).
//
// A stop:
//   page    the data-page it runs on; the tour goes there first
//   target  CSS selector; the first visible match gets the spotlight
//   title, body
//   needs   a selector that must match for body to fit; when it doesn't,
//           the stop shows otherwise instead (still on target)
//   empty   what to say, centred, when target isn't on screen. A stop
//           without one is left out when its target isn't there.
//   union   spotlight every visible match of target together
//   step    the welcome tour's numbered step this stop belongs to; the
//           card counts steps, not stops
//
// The welcome tour's first two steps are a practice sale (tour.js's demo):
//   demo    only when the page can run it; nodemo stops stand in otherwise
//   interact clicks reach the target (and allow, if set) instead of the
//           overlay; tour.js catches the ones that would act for real
//   act     what tapping the target, or the card's button, does: pick a
//           meal, start the practice sale, edit its price, sell it
//   show    what runs as the stop shows: 'open' opens a buyer's row, 'jar'
//           drops the practice sale's money into the Money jar
//   sold    the body to use once the practice sale has sold; {amount} is
//           what it sold for
//   button  the label of the card's button on such a stop
//   noBack  no Back button: the stop before it can't be shown again

const LIVE_BODY = "Each running sale gets a card here. Buyers' offers sit on the price bar. Tap a buyer to open the chat, or to mark them paid with Sold · send QR when they paid some other way. Edit prices changes your range, and Stop selling takes the offer down.";
const LIVE_EMPTY = "When a meal is on sale, its card shows up here with every buyer's offer. That's where you open a buyer's chat, change the price or stop the sale.";
const SELL_TAIL = 'set your lowest and highest price, then Start now, or Schedule it to go up just before the meal. The bot posts and haggles from your WhatsApp, so you can close this tab.';
const NO_MEALS = `Today's meals show up here: register on the mess site, and any meal that hasn't been served yet can be sold. Tap one, ${SELL_TAIL}`;

const TOURS = {
  welcome: [
    // Step 1, a practice sale: pick a meal, set the prices, start it.
    {
      step: 1, demo: true, page: 'home', target: '#rail', title: 'Sell a meal',
      body: "Tap one of today's meals.",
      empty: 'Your meals show up here once you register them on the mess site. Tap Show me to try selling one.',
      interact: true, act: 'pick', button: 'Show me',
    },
    {
      step: 1, demo: true, page: 'home', target: '#sheet .pr-vals, #sheet .dual', union: true, title: 'Set your prices',
      body: 'Drag the ends, or type the prices. The bot opens at the highest and haggles down, reaching the lowest only as the meal nears its end. It never goes below it.',
      interact: true,
    },
    {
      step: 1, demo: true, page: 'home', target: '#sheet .sell-acts', title: 'Start or schedule',
      body: 'Start now posts the offer to your groups straight away. Schedule puts it up just before the meal starts, so you can set it up in the morning. Tap one: this is a practice run and nothing gets posted.',
      interact: true, act: 'start', button: 'Start it',
    },
    // Step 2, the practice sale running.
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo', title: 'While it sells',
      body: 'Your sale gets a card here. This one is for practice and only you can see it. Buyers reply to your post in the groups, and the bot talks to each of them in their DMs.',
      noBack: true,
    },
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo .live-track', title: "Every buyer's offer",
      body: "Each buyer's offer is pinned on your price range, the shaded part: lowest on the left, opening price on the right.",
    },
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo .live-buyers', title: 'Talk to buyers',
      body: "Tap a buyer to see the haggle and their chat with the bot. Riya's row says Paid another way: she needs you. Try opening it.",
      interact: true,
    },
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo .live-buyer.open .live-acts', title: 'When a buyer needs you', show: 'open',
      body: "Sold · send QR finishes a sale they paid for outside WhatsApp Pay and sends them the meal QR. Mute stops the bot replying to them. Open chat, on a real buyer, jumps to them in WhatsApp.",
    },
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo .live-foot .live-pill:not(.stop)', title: 'Change the price',
      body: 'Edit prices changes your range while it sells, and Stop selling beside it takes the offer down. Prices already quoted or agreed stand. Tap Edit prices to drop your opening price.',
      interact: true, act: 'edit', button: 'Drop it',
    },
    {
      step: 2, demo: true, page: 'home', target: '.live-sale.is-demo .live-buyer[data-key="kabir"]', title: 'Sold',
      body: "Kabir agreed a price and is paying on WhatsApp Pay. The bot checks the payment, sends him the meal QR, and the money is yours. Tap Sell it to watch.",
      act: 'sell', button: 'Sell it',
    },
    // Without the practice sale: the same two steps, told.
    {
      step: 1, nodemo: true, page: 'home', target: '#rail', title: 'Sell a meal',
      body: `Tap one of today's meals, ${SELL_TAIL}`,
      needs: '#railNodes button',
      otherwise: NO_MEALS,
      empty: NO_MEALS,
    },
    { step: 2, nodemo: true, page: 'home', target: '#liveSales', title: 'While it sells', body: LIVE_BODY, empty: LIVE_EMPTY },
    {
      step: 3, page: 'money', target: '#jar', title: 'Your earnings',
      body: "The jar fills with what you've earned this month, measured against your mess bill.",
      sold: "Kabir's {amount} just went in. The jar fills with what you've earned this month, measured against your mess bill. This practice money comes back out when the tour ends.",
      show: 'jar', noBack: true,
    },
    {
      step: 4, page: 'money', target: '.week', title: 'The calendar',
      body: 'Every meal you registered, a week at a time. Tap one coming up to sell it or schedule it ahead. Tap a scheduled one to change its price or unschedule it.',
    },
    {
      step: 5, page: 'money', target: '#pills .add.mp-rule', title: 'Recurring rules',
      body: 'Tap + Rule to sell the same meals every week, like every weekday lunch. The rule schedules each one for you.',
      empty: 'Recurring rules sell the same meals every week, like every weekday lunch. Add one from the + Rule button on this page.',
    },
    {
      step: 6, page: 'money', target: '.shell-help', title: 'Help on any page',
      body: 'Tap ? on any page for a tour of everything on it, one feature at a time. Settings and alerts are under your avatar.',
    },
  ],

  home: [
    { page: 'home', target: '#verdict', title: 'At a glance', body: "This line sums up your day: what needs you, or that you're all set." },
    { page: 'home', target: '#rail', title: "Today's meals", body: 'Each meal today and where it stands: registered, scheduled, on sale or sold. Tap one to sell it.' },
    { page: 'home', target: '#fixes', title: 'Needs you', body: "Problems the bot can't sort out alone, like a refund to send or a sale that stopped. Each card has the button that fixes it." },
    { page: 'home', target: '#liveSales', title: 'Selling now', body: LIVE_BODY, empty: LIVE_EMPTY },
    { page: 'home', target: '#nudge', title: 'Next meal', body: "Your next meal that nobody is selling yet. Sell it from here, or skip it." },
    { page: 'home', target: '.attn-bell', title: 'Alerts on this device', body: 'Turn on alerts so this device pings you when a buyer or a sale needs you.' },
    { page: 'home', target: '.shell-avatar', title: 'Your menu', body: 'Settings, your account and the welcome tour live here.' },
  ],

  buy: [
    {
      page: 'buy', target: '#grid', title: 'Meals for sale',
      body: "Every meal on offer in your mess groups, merged so a post shared in three groups shows once. Each tile has the price (? when none was given), the meal and the diet mark, and its bottom bar drains as the meal's serving time runs out.",
    },
    {
      page: 'buy', target: '#grid .slot.item', title: 'Buy one',
      body: 'Tap a listing to see the seller and every copy of their post. Message seller opens a WhatsApp chat with them, with a greeting filled in. You agree the price and pay them yourself; messwa sends nothing for you here.',
    },
    { page: 'buy', target: '#tabs', title: 'Messes', body: 'One tab per mess, with a count of what each has on offer.' },
    { page: 'buy', target: '#ctlRow', title: 'Sort and filter', body: "Sort by newest or by price, and filter by diet or meal, or show listings already sold. The last button switches to people asking to buy, if you have a meal they want. Tap a button again to flip or cycle it." },
    { page: 'buy', target: '#day', title: "Today's meals", body: 'The day from 06:00 to midnight, one block per meal. The bright one is being served now. A coin means you sold or offered that meal.' },
    { page: 'buy', target: '#pulse', title: 'Market pulse', body: 'How busy each mess is right now: messages and sales a minute, over the window you pick. A busy market sells faster.' },
  ],

  money: [
    { page: 'money', target: '#jar', title: 'This month', body: "What you've earned this month. The jar fills toward your mess bill." },
    { page: 'money', target: '#recap', title: 'Weekly recap', body: 'A summary of each week: what sold and for how much. The arrows go to earlier weeks.' },
    { page: 'money', target: '#pills .add.mp-rule', title: 'Recurring rules', body: 'Tap + Rule to sell the same meals every week, like every weekday lunch. Each rule then gets its own pill here; tap it to change or pause the rule.' },
    { page: 'money', target: '#pills .add:not(.mp-rule)', title: "A friend's meal", body: "Sell a meal for a friend. It runs like your own sales but stays out of your totals." },
    { page: 'money', target: '.week', title: 'The calendar', body: 'Every meal you registered, four weeks back and four ahead. Tap one to see what happened to it, or to sell, schedule or unschedule it.' },
    { page: 'money', target: '#calMulti', title: 'Pick several', body: 'Turn this on to set many meals at once, like scheduling a whole week.' },
    { page: 'money', target: '#lfilter', title: 'Show only', body: 'Narrow the calendar to one kind of meal, like sold or scheduled.' },
  ],

  settings: [
    { page: 'settings', target: '#lib', title: 'How the bot sells', body: 'Your main settings read as one sentence. Tap a blank to change it: the groups, when offers go up, who can buy, how the bot haggles, how buyers pay and when it reposts.' },
    { page: 'settings', target: '#notifyHost', title: 'Alerts', body: 'Pick how you hear about problems: a WhatsApp message to yourself, a push on this device, or both. Alerts save on their own.' },
    { page: 'settings', target: '#adv', title: 'Advanced', body: 'Finer controls, like the gap between group posts and how long to keep chats.' },
    { page: 'settings', target: '#save', title: 'Save', body: 'Changes wait here until you save them. Undo puts them back.' },
  ],

  account: [
    { page: 'account', target: '#signupsBox', title: 'Sign-up requests', body: 'People waiting to join. Approve or decline them here.' },
    { page: 'account', target: 'section[aria-label="WhatsApp"]', title: 'WhatsApp', body: 'The WhatsApp the bot sells from. Link it again here if it gets logged out.' },
    { page: 'account', target: 'section[aria-label="Mess API key"]', title: 'Mess API key', body: 'Lets messwa read your registered meals and fetch the meal QR it sends buyers.' },
    { page: 'account', target: 'section[aria-label="MCP tokens"]', title: 'MCP tokens', body: 'Let an AI assistant use messwa for you. Make one token per device and revoke it when you stop using it.' },
    { page: 'account', target: 'section[aria-label="Password"]', title: 'Password', body: 'Changing it signs you out everywhere else.' },
  ],
};

// AUTO_TOURS are the tours that start on their own, the first time an
// account opens the page, until the account finishes or closes them (api/me's
// tours_done).
const AUTO_TOURS = { home: 'welcome', buy: 'buy' };

// Where each page lives, for a tour that moves between them.
const TOUR_HREF = { home: './', buy: 'buy.html', money: 'sales.html', settings: 'settings.html', account: 'account.html' };

// hasHelp reports whether a page has its own ? tour.
function hasHelp(page) { return page !== 'welcome' && Object.hasOwn(TOURS, page); }

// planStops is the stops a tour makes. A stop that is part of the practice
// sale stays only when demo is true, and its stand-in only when it's false.
// Stops on page whose target isn't shown (shown(selector) is false) and
// that have nothing to say without it are left out; so are practice-sale
// stops after the first, whose targets the practice itself puts up. Stops
// on other pages stay, since they can't be checked from here.
function planStops(stops, page, shown, demo = false) {
  return stops.filter((s) => {
    if (s.demo && !demo) return false;
    if (s.nodemo && demo) return false;
    if (s.page !== page) return true;
    if (s.demo) return true;
    return !!s.empty || shown(s.target);
  });
}

// stopCount is the card's count: "Step 2 of 6" for the welcome tour, whose
// stops carry steps, else "3 of 7". dots are the marks under it, one per
// step (or stop), with the current one's index.
function stopCount(stops, at) {
  const s = stops[at];
  if (s && s.step) {
    const steps = [...new Set(stops.map((x) => x.step))].sort((a, b) => a - b);
    return { text: `Step ${s.step} of ${steps[steps.length - 1]}`, dots: steps.length, on: steps.indexOf(s.step) };
  }
  return { text: `${at + 1} of ${stops.length}`, dots: stops.length, on: at };
}

// stopText is what a stop says, given what's on screen: its target shown,
// and whether its needs selector matches.
function stopText(stop, targetShown, needsMet) {
  if (!targetShown) return stop.empty || stop.body;
  if (stop.needs && !needsMet) return stop.otherwise || stop.body;
  return stop.body;
}

// placeCard works out where the card goes, in viewport pixels. hole is the
// spotlight's rect (or null for a centred card), card the card's size,
// view the space it may use: {w, h, top, bottom}, where bottom stops above
// a phone's tab bar. Phones (w <= 720) get a card the full width less the
// gutters. It returns {left, top, width, side}, side being where the card
// sits: 'below', 'above', 'over' (on top of a target too tall for either)
// or 'centre'.
function placeCard(hole, card, view) {
  const gap = 12, edge = 16;
  const width = view.w <= 720 ? view.w - edge * 2 : Math.min(card.w, view.w - edge * 2);
  const clampX = (x) => Math.max(edge, Math.min(x, view.w - edge - width));
  if (!hole) {
    return { left: clampX((view.w - width) / 2), top: Math.max(view.top + edge, (view.top + view.bottom - card.h) / 2), width, side: 'centre' };
  }
  const left = clampX(hole.left + hole.width / 2 - width / 2);
  const below = view.bottom - (hole.top + hole.height) - gap;
  const above = hole.top - view.top - gap;
  if (below >= card.h + edge / 2) return { left, top: hole.top + hole.height + gap, width, side: 'below' };
  if (above >= card.h + edge / 2) return { left, top: hole.top - gap - card.h, width, side: 'above' };
  // Neither side has room: the target fills the screen, so the card sits
  // over its bottom edge.
  return { left, top: Math.max(view.top + edge, view.bottom - card.h - edge), width, side: 'over' };
}
