// The macOS half of package desktop. osascript runs this file, reads one JSON
// request on standard input and prints one JSON answer; driver_darwin.go is
// the only caller. It makes no rule of its own: it reports what the window
// server says, and it sends the steps it is handed, in order, to the one
// program it was told to send them to, or sends nothing. The request is data
// on a pipe: it is never script text and never an argument another process
// could read.
ObjC.import("CoreGraphics");
ObjC.import("ApplicationServices");
ObjC.import("Foundation");
ObjC.import("AppKit");

// Two calls the bridge has no entry for, and two whose entries take no buffer.
ObjC.bindFunction("CGPreflightScreenCaptureAccess", ["bool", []]);
ObjC.bindFunction("AXIsProcessTrusted", ["bool", []]);
ObjC.bindFunction("CGEventKeyboardSetUnicodeString", ["void", ["void *", "unsigned long", "void *"]]);
ObjC.bindFunction("CGEventKeyboardGetUnicodeString", ["void", ["void *", "unsigned long", "void *", "void *"]]);
// The accessibility calls that put one window of a program on top (raise).
ObjC.bindFunction("AXUIElementCreateApplication", ["id", ["int"]]);
ObjC.bindFunction("AXUIElementCopyAttributeValue", ["int", ["id", "id", "id *"]]);
ObjC.bindFunction("AXUIElementSetAttributeValue", ["int", ["id", "id", "id"]]);
ObjC.bindFunction("AXUIElementPerformAction", ["int", ["id", "id"]]);
// The accessibility calls that say which program has the keyboard (front).
ObjC.bindFunction("AXUIElementCreateSystemWide", ["id", []]);
ObjC.bindFunction("AXUIElementGetPid", ["int", ["id", "int *"]]);
// The two calls that have macOS show its own request for a permission (ask).
ObjC.bindFunction("CGRequestScreenCaptureAccess", ["bool", []]);
ObjC.bindFunction("AXIsProcessTrustedWithOptions", ["bool", ["id"]]);

// The list in System Settings that holds each permission's switch.
var PANES = {
  screen: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
  input: "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
};

// Event types by button: left, right, middle.
var DOWN = [1, 3, 25], UP = [2, 4, 26], DRAGGED = [6, 7, 27];

// info reports the displays (in points, the unit events use), whether this
// process may read the screen and send events, and the program in front.
// Neither permission call asks the user for anything. The displays come
// from AppKit's list, because the bridge reads only the first entry of the
// array CoreGraphics' own list call fills in; each one's rectangle is still
// CoreGraphics', whose origin (the main display's top-left) is the one
// events use.
function info() {
  var displays = [], screens = $.NSScreen.screens;
  for (var i = 0; i < screens.count; i++) {
    var id = ObjC.unwrap(screens.objectAtIndex(i).deviceDescription.objectForKey("NSScreenNumber"));
    var b = $.CGDisplayBounds(id);
    displays.push({main: $.CGDisplayIsMain(id) ? true : false,
      x: b.origin.x, y: b.origin.y, w: b.size.width, h: b.size.height});
  }
  return {displays: displays, screen: $.CGPreflightScreenCaptureAccess(), input: $.AXIsProcessTrusted(),
    front: front().name};
}

// ask opens the list in System Settings that holds one permission's switch,
// then has macOS show its own request for it. The list comes first, so a
// request that blocks until the driver gives up still leaves the right list
// on the screen. live false is the driver's own test: it names the list and
// asks for nothing.
function ask(what, live) {
  var pane = PANES[what];
  if (!pane) throw new Error("unknown-permission:" + what);
  if (!live) return {pane: pane, opened: false};
  var opened = $.NSWorkspace.sharedWorkspace.openURL($.NSURL.URLWithString(pane)) ? true : false;
  if (what === "screen") $.CGRequestScreenCaptureAccess();
  else $.AXIsProcessTrustedWithOptions($.NSDictionary.dictionaryWithObjectForKey($.NSNumber.numberWithBool(true), $("AXTrustedCheckOptionPrompt")));
  return {pane: pane, opened: opened};
}

// program names a process: its name, its bundle id, and whether it is an
// ordinary program with windows of its own (not the Dock, the window server
// or a menu bar extra, whose windows are see-through layers over everything).
var programs = {};
function program(pid) {
  if (programs[pid]) return programs[pid];
  var app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(pid);
  var p = {pid: pid, name: "", id: "", regular: false};
  if (app && !app.isNil()) {
    p.name = ObjC.unwrap(app.localizedName) || "";
    p.id = ObjC.unwrap(app.bundleIdentifier) || "";
    p.regular = app.activationPolicy === $.NSApplicationActivationPolicyRegular;
  }
  return programs[pid] = p;
}

// front is the program that has the keyboard. That is the program in front,
// unless a panel of another program has taken the keyboard without coming to
// the front, as Spotlight's does. macOS then still names the program behind
// the panel as the one in front, and the accessibility API names the one the
// keys go to (TEN-652: a card said "into TextEdit" for text that went into
// Spotlight).
//
// The accessibility API answers only a process that has the grant to work
// other programs and has spoken to the window server (asking for the screens
// does it), and for some programs in front it has no answer. In each of those
// cases the program in front stands. Measured on macOS 26.5: an answer in
// under 100 ms the first time and about 1 ms after.
//
// ponytail: a panel that takes the keyboard while the accessibility API has
// no answer is still reported as the program behind it. Nothing else public
// says who has the keyboard.
var spoken = false;
function front() {
  var app = $.NSWorkspace.sharedWorkspace.frontmostApplication;
  var f = (!app || app.isNil()) ? {pid: 0, name: "", id: "", regular: false} : program(app.processIdentifier);
  if (!$.AXIsProcessTrusted()) return f;
  if (!spoken) spoken = $.NSScreen.screens.count >= 0;
  var holder = Ref(), pid = Ref();
  if ($.AXUIElementCopyAttributeValue($.AXUIElementCreateSystemWide(), $("AXFocusedApplication"), holder)) return f;
  if ($.AXUIElementGetPid(holder[0], pid) || !pid[0] || pid[0] === f.pid) return f;
  var k = program(pid[0]);
  return k.name ? k : f;
}

// windows lists what is on screen, front to back.
function windows() {
  return ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo($.kCGWindowListOptionOnScreenOnly, 0)));
}

// strip says whether x,y is on a display's menu bar or on the edge the Dock
// keeps for itself, by comparing each display with the part of it programs
// may use. AppKit measures from the main display's bottom-left corner.
function strip(x, y) {
  var screens = $.NSScreen.screens, ay = $.CGDisplayBounds($.CGMainDisplayID()).size.height - y;
  for (var i = 0; i < screens.count; i++) {
    var s = screens.objectAtIndex(i), f = s.frame, v = s.visibleFrame;
    if (x < f.origin.x || x >= f.origin.x + f.size.width || ay <= f.origin.y || ay > f.origin.y + f.size.height) continue;
    if (ay > v.origin.y + v.size.height) return "menubar";
    if (ay <= v.origin.y || x < v.origin.x || x >= v.origin.x + v.size.width) return "dock";
    return "";
  }
  return "";
}

// top is the window a program has in front of its others, as the window
// server numbers it, or 0 when it has none on screen.
function top(list, pid) {
  for (var i = 0; i < list.length; i++) {
    if (list[i].kCGWindowOwnerPID === pid && list[i].kCGWindowLayer === 0) return list[i];
  }
  return {kCGWindowNumber: 0};
}

// aim names what an action would act on. With a position: the program whose
// window is on top there, or the menu bar (which is the front program's), or
// the Dock. Without one: the program that has the keyboard. title is the
// window's, which macOS gives only to a process allowed to read the screen;
// win is its number, which outlives a change of title.
function aim(at) {
  var f = front(), list = windows();
  if (!at) {
    var t = top(list, f.pid);
    return {pid: f.pid, name: f.name, id: f.id, title: t.kCGWindowName || "", win: t.kCGWindowNumber, where: "keyboard"};
  }
  var s = strip(at.x, at.y);
  if (s === "menubar") return {pid: f.pid, name: f.name, id: f.id, title: "", where: "menubar"};
  if (s === "dock") return {pid: 0, name: "Dock", id: "", title: "", where: "dock"};
  for (var i = 0; i < list.length; i++) {
    var w = list[i], b = w.kCGWindowBounds;
    if (w.kCGWindowAlpha === 0 || at.x < b.X || at.x >= b.X + b.Width || at.y < b.Y || at.y >= b.Y + b.Height) continue;
    var p = program(w.kCGWindowOwnerPID);
    // A panel that has the keyboard is clicked like a window, whatever kind
    // of program owns it: Spotlight's results are.
    if (!p.regular && p.pid !== f.pid) continue;
    return {pid: p.pid, name: p.name, id: p.id, title: w.kCGWindowName || "", win: w.kCGWindowNumber, where: "window"};
  }
  return {pid: 0, name: "", id: "", title: "", where: "nothing"};
}

// switchable lists what a person could switch to, the front one first: every
// ordinary program's windows on this Space, then one entry with no window
// (away) for each program that has none here, because it is hidden, or its
// windows are minimized or on another Space. The windows such a program keeps
// off screen are not listed one by one: most are not windows a person ever
// sees (a menu bar's backing, a panel waiting to be shown).
function switchable() {
  var out = [], here = {}, list = windows();
  for (var i = 0; i < list.length; i++) {
    var w = list[i], b = w.kCGWindowBounds, p = program(w.kCGWindowOwnerPID);
    if (w.kCGWindowLayer !== 0 || w.kCGWindowAlpha === 0 || !p.regular) continue;
    here[p.pid] = true;
    out.push({pid: p.pid, name: p.name, id: p.id, title: w.kCGWindowName || "", win: w.kCGWindowNumber,
      where: "window", x: b.X, y: b.Y, w: b.Width, h: b.Height});
  }
  var apps = $.NSWorkspace.sharedWorkspace.runningApplications;
  for (var j = 0; j < apps.count; j++) {
    var a = program(apps.objectAtIndex(j).processIdentifier);
    if (a.regular && !here[a.pid]) out.push({pid: a.pid, name: a.name, id: a.id, title: "", win: 0, where: "window", away: true});
  }
  return out;
}

// raise finishes bringing a window forward. The driver has already asked its
// program to the front; this waits for it, and when the program came forward
// with another of its windows on top, puts req.win there. The accessibility
// API is what moves one window, and it names windows where the window server
// numbers them, with nothing public to join the two: so each window with
// req.title is raised in turn until the window server says req.win is on top.
// "not-in-front" means the program never arrived; "window-behind" means it
// did, under another of its own windows; "no-windows" that the accessibility
// API would not list them.
function raise(req) {
  for (var tries = 40, f = front(); f.pid !== req.pid; f = front()) {
    if (--tries <= 0) throw new Error("not-in-front:" + (f.name || "another program"));
    delay(0.05);
  }
  function onTop() { return top(windows(), req.pid).kCGWindowNumber === req.win; }
  if (!req.win || onTop()) return;
  if (!$.AXIsProcessTrusted()) throw new Error("no-input-access");
  var all = Ref(), yes = $.NSNumber.numberWithBool(true);
  var err = $.AXUIElementCopyAttributeValue($.AXUIElementCreateApplication(req.pid), $("AXWindows"), all);
  if (err) throw new Error("no-windows:" + err);
  for (var i = 0; i < all[0].count; i++) {
    var w = all[0].objectAtIndex(i), title = Ref();
    if ($.AXUIElementCopyAttributeValue(w, $("AXTitle"), title) || ObjC.unwrap(title[0]) !== req.title) continue;
    $.AXUIElementPerformAction(w, $("AXRaise"));
    $.AXUIElementSetAttributeValue(w, $("AXMain"), yes);
    for (var n = 10; n > 0; n--) {
      if (onTop()) return;
      delay(0.05);
    }
  }
  throw new Error("window-behind:" + (top(windows(), req.pid).kCGWindowName || "another window"));
}

// gone says whether window number win, of program pid, has closed. The
// window server cannot simply be asked. It keeps a closed window in its list
// until the program's next event (TextEdit's stayed for eight seconds), and a
// window that is minimized, hidden, on another Space or behind a tab of its
// own window is as absent from the screen as a closed one. So a window is
// gone when it is in no list at all, or when it is off the screen and nothing
// explains that: its program is not hidden, no window of the program has
// taken its exact place (a tab), and the program holds no minimized window
// under its title (any minimized window, when the title is not known).
//
// ponytail: a window sent to another Space reads as closed. Nothing public
// says which Space a window is on.
function gone(req) {
  var on = windows(), was = null;
  var all = ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo($.kCGWindowListOptionAll, 0)));
  for (var i = 0; i < on.length; i++) {
    if (on[i].kCGWindowNumber === req.win) return false;
  }
  for (var j = 0; j < all.length; j++) {
    if (all[j].kCGWindowNumber === req.win) was = all[j].kCGWindowBounds;
  }
  if (!was) return true;
  var app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(req.pid);
  if (!app || app.isNil() || app.hidden || !$.AXIsProcessTrusted()) return false;
  for (var k = 0; k < on.length; k++) {
    var b = on[k].kCGWindowBounds;
    if (on[k].kCGWindowOwnerPID === req.pid && on[k].kCGWindowLayer === 0 &&
        b.X === was.X && b.Y === was.Y && b.Width === was.Width && b.Height === was.Height) return false;
  }
  var wins = Ref();
  if ($.AXUIElementCopyAttributeValue($.AXUIElementCreateApplication(req.pid), $("AXWindows"), wins)) return false;
  for (var n = 0; n < wins[0].count; n++) {
    var w = wins[0].objectAtIndex(n), min = Ref(), title = Ref();
    if ($.AXUIElementCopyAttributeValue(w, $("AXMinimized"), min) || !min[0].boolValue) continue;
    if (!req.title || (!$.AXUIElementCopyAttributeValue(w, $("AXTitle"), title) && ObjC.unwrap(title[0]) === req.title)) return false;
  }
  return true;
}

function mouse(type, s) {
  var e = $.CGEventCreateMouseEvent(null, type, {x: s.x, y: s.y}, s.button || 0);
  if (s.clicks) $.CGEventSetIntegerValueField(e, $.kCGMouseEventClickState, s.clicks);
  $.CGEventSetFlags(e, s.flags || 0);
  return e;
}

// text returns a key event that carries a character instead of a key, so the
// keyboard layout plays no part. The driver sends one character to an
// event. Its flags are cleared: a new event takes on whatever modifier keys
// are held down at that moment, and text typed with Command held is not text.
function text(s, down) {
  var d = $.NSString.alloc.initWithUTF8String(s).dataUsingEncoding($.NSUTF16LittleEndianStringEncoding);
  var e = $.CGEventCreateKeyboardEvent(null, 0, down);
  $.CGEventKeyboardSetUnicodeString(e, d.length / 2, d.bytes);
  $.CGEventSetFlags(e, 0);
  return e;
}

// codeFor finds the key that makes character ch on the keyboard layout in
// use, by asking what each key makes. A chord is pressed by key code, and
// which code is the letter Z depends on the layout.
var layout = null;
function codeFor(ch) {
  if (!layout) {
    layout = {};
    for (var code = 50; code >= 0; code--) {
      var e = $.CGEventCreateKeyboardEvent(null, code, true);
      var len = $.NSMutableData.dataWithLength(8), buf = $.NSMutableData.dataWithLength(16);
      $.CGEventKeyboardGetUnicodeString(e, 4, len.mutableBytes, buf.mutableBytes);
      var made = $.NSString.alloc.initWithDataEncoding(buf, $.NSUTF16LittleEndianStringEncoding).js.replace(/\u0000+$/, "");
      if (made) layout[made.toLowerCase()] = code;
    }
  }
  if (layout[ch] === undefined) throw new Error("no-key:" + ch);
  return layout[ch];
}

function isKey(s) { return s.op === "keydown" || s.op === "keyup" || s.op === "text"; }

// offTarget says what a step would reach instead of req's program, or "".
// A pointer step must find that program on top where it presses, releases
// or turns the wheel; a key step must find it holding the keyboard. With
// req.front a press must find it in front as well: the first press on a
// window of a program that is not in front only brings it forward.
function offTarget(req, s) {
  var f = front();
  if (isKey(s)) return f.pid === req.pid ? "" : (f.name || "another program");
  var a = aim({x: s.x, y: s.y});
  if (a.pid !== req.pid || a.where !== req.where) return a.name || "something else";
  return req.front && s.op === "down" && f.pid !== req.pid ? (f.name || "another program") : "";
}

// send builds every step's event and, unless post is false, hands it to the
// window server. post false is the driver's own test: it proves each call
// resolves on this macOS without moving anything. macOS drops the events of
// a process it has not allowed and reports nothing, so that is asked first.
//
// With a program named (req.pid), nothing is sent unless every pointer step
// and the first key step would reach it; with wait, that is given a moment
// to become true, because the driver has just asked the program to come to
// the front. Each later key step is checked again as it is sent: a key can
// itself change which program has the keyboard. "not-on-target" means
// nothing was sent; "interrupted" means the steps before it were.
function send(req, post) {
  var steps = req.steps, aimed = req.pid !== undefined;
  if (post && !$.AXIsProcessTrusted()) throw new Error("no-input-access");
  var at = {}, checks = [], keyed = false;
  steps.forEach(function (s) {
    if (s.char) s.code = codeFor(s.char);
    if (s.op === "move") at = {x: s.x, y: s.y};
    if (s.op === "wheel") { s.x = at.x; s.y = at.y; }
    if (s.op === "down" || s.op === "up" || s.op === "wheel" || (isKey(s) && !keyed)) checks.push(s);
    keyed = keyed || isKey(s);
  });
  if (aimed) {
    for (var tries = req.wait ? 30 : 1, off = ""; tries > 0; tries--) {
      off = "";
      for (var i = 0; i < checks.length && !off; i++) off = offTarget(req, checks[i]);
      if (!off) break;
      if (tries > 1) delay(0.05);
    }
    if (off) throw new Error("not-on-target:" + off);
  }
  function emit(e) { if (post) $.CGEventPost($.kCGHIDEventTap, e); }
  var sent = false;
  steps.forEach(function (s) {
    if (aimed && sent && (s.op === "keydown" || s.op === "text")) {
      var off = offTarget(req, s);
      if (off) throw new Error("interrupted:" + off);
    }
    sent = sent || isKey(s);
    switch (s.op) {
    case "move": emit(mouse(s.held ? DRAGGED[s.button] : $.kCGEventMouseMoved, s)); break;
    case "down": emit(mouse(DOWN[s.button], s)); break;
    case "up": emit(mouse(UP[s.button], s)); break;
    case "wheel": emit($.CGEventCreateScrollWheelEvent2(null, $.kCGScrollEventUnitLine, 2, s.dy, s.dx, 0)); break;
    case "keydown": case "keyup":
      var e = $.CGEventCreateKeyboardEvent(null, s.code, s.op === "keydown");
      $.CGEventSetFlags(e, s.flags || 0);
      emit(e); break;
    case "text": emit(text(s.text, true)); emit(text(s.text, false)); break;
    case "pause": if (post) delay(s.ms / 1000); break;
    default: throw new Error("unknown step " + s.op);
    }
  });
}

function run() {
  var data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile;
  var req = JSON.parse($.NSString.alloc.initWithDataEncoding(data, $.NSUTF8StringEncoding).js);
  switch (req.op) {
  case "info": return JSON.stringify(info());
  case "ask": return JSON.stringify(ask(req.what, req.post === true));
  case "aim": return JSON.stringify(aim(req.at));
  case "send": send(req, req.post !== false); return "{}";
  case "windows": return JSON.stringify(switchable());
  case "raise": raise(req); return "{}";
  case "gone": return JSON.stringify({gone: gone(req)});
  }
  throw new Error("unknown request " + req.op);
}
