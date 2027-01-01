// simconnect in-sim add-on API (github.com/mrlm-net/simconnect, pkg/insim):
// the core. The EFB loads this script with every flight; it shows no app of
// its own. It loads the handlers listed in HANDLERS (handlers/<name>.js,
// each calling window.__mrlmInsim.register), then answers asks over the
// CommBus.
//
// Ask on "mrlm.insim.ask": {"id", "handler", "req": {...}}.
// Answer on "mrlm.insim.answer": {"id", "handler", "version", "ok": true,
// "res": {...}} or {"id", "handler", "version", "ok": false, "error",
// "code"}; code "unknown_handler" when the package has no such handler.
// Hello when the handlers are loaded: {"kind": "hello", "version",
// "handlers": {"<name>": <handler version>}, "failed": [names that did not
// load]}. The handler "ping" answers {"version", "handlers"}. An answer
// over PART_SIZE goes in parts (send).
//
// Asks run one at a time, whatever their handler (a setup var such as BUS
// LOOKUP INDEX is not changed by another ask half way). An ask heard again
// with the same id is not run again: its answer, when there is one, is sent
// again (every part of it).
(function () {
	'use strict';
	if (window.__mrlmInsim) return;

	var VERSION = 1;
	var ASK = 'mrlm.insim.ask';
	var ANSWER = 'mrlm.insim.answer';
	var KEEP = 60000;
	var LOAD_WAIT = 5000;
	// ASK_WAIT: the longest one ask may run before it is answered as timed
	// out, so a handler stuck on a sim call never holds up the asks after it.
	var ASK_WAIT = 20000;
	// PART_SIZE: the most answer JSON (characters) sent in one Coherent.call;
	// a longer answer goes in parts (send). An estimate, not measured: small
	// answers always arrived, 3.9 MB did not; nothing in between was tried.
	var PART_SIZE = 16000;
	// The handler files in handlers/, by name (a file may register several
	// handlers): add a file, list it here.
	var HANDLERS = ['simvar', 'weather', 'metar', 'facility'];

	var handlers = {};
	var versions = {};
	var failed = [];

	// register adds handler name (its version, a whole number) whose fn
	// takes the ask's req and returns its res, or a Promise of it.
	function register(name, version, fn) {
		handlers[name] = fn;
		versions[name] = version;
	}
	// once reports whether handler file name runs now: true the first time
	// only (the EFB loads the app folder's scripts itself, the core too).
	var ran = {};
	function once(name) {
		if (ran[name]) return false;
		ran[name] = true;
		return true;
	}
	window.__mrlmInsim = { register: register, version: VERSION, once: once };

	register('ping', 1, function () {
		return { version: VERSION, handlers: versions };
	});

	// Answers go out with Coherent.call: the listener's own call is never
	// answered in this sim version (measured 2026-12-30). One call of
	// several MB is lost (a 3.9 MB boundaries answer, measured live
	// 2027-01-01), so an answer whose JSON is over PART_SIZE characters
	// goes out in parts, one call each: {"kind": "part", "partOf": <id>,
	// "handler", "version", "part": <0-based>, "parts": <n>, "data": <a
	// slice of the answer's JSON>}. The parts carry no "id": a client
	// that does not know them leaves them alone.
	function call(s) {
		Coherent.call('COMM_BUS_SIMCONNECT_CALLBACK', ANSWER, s);
	}
	function send(o) {
		o.version = VERSION;
		var s = JSON.stringify(o);
		if (s.length <= PART_SIZE || !o.id) {
			call(s);
			return;
		}
		var parts = slices(s, PART_SIZE);
		parts.forEach(function (d, i) {
			call(JSON.stringify({ kind: 'part', partOf: o.id, handler: o.handler, version: VERSION, part: i, parts: parts.length, data: d }));
		});
	}
	// slices cuts s into pieces of at most n characters, never between the
	// two halves of a surrogate pair.
	function slices(s, n) {
		var out = [];
		var at = 0;
		while (at < s.length) {
			var end = Math.min(at + n, s.length);
			var c = s.charCodeAt(end - 1);
			if (end < s.length && end - at > 1 && c >= 0xd800 && c <= 0xdbff) end--;
			out.push(s.slice(at, end));
			at = end;
		}
		return out;
	}

	// The handlers' folder: beside this script.
	var here = (document.currentScript && document.currentScript.src) || '';
	var base = here ? here.replace(/[^\/]*$/, '') : 'coui://html_ui/efb_ui/efb_apps/mrlm_insim/';

	function load(name) {
		return new Promise(function (resolve) {
			var done = false;
			function end(ok) {
				if (done) return;
				done = true;
				if (!ok) failed.push(name);
				resolve();
			}
			try {
				var s = document.createElement('script');
				s.src = base + 'handlers/' + name + '.js';
				s.onload = function () {
					end(true);
				};
				s.onerror = function () {
					end(false);
				};
				(document.head || document.body || document.documentElement).appendChild(s);
			} catch (e) {
				end(false);
			}
			setTimeout(function () {
				end(false);
			}, LOAD_WAIT);
		});
	}
	var ready = Promise.all(HANDLERS.map(load));

	// seen: the answer of each id, null while it runs; forgotten after KEEP.
	var seen = {};
	var queue = [];
	var busy = false;
	function next() {
		if (busy || !queue.length) return;
		busy = true;
		var q = queue.shift();
		var over = false;
		var watch = setTimeout(function () {
			finish({ id: q.id, handler: q.handler, ok: false, code: 'timeout', error: 'handler ' + String(q.handler) + ' gave no answer in ' + ASK_WAIT + ' ms' });
		}, ASK_WAIT);
		function finish(a) {
			if (over) return;
			over = true;
			clearTimeout(watch);
			seen[q.id] = { at: Date.now(), answer: a };
			busy = false;
			send(a);
			next();
		}
		ready
			.then(function () {
				var fn = handlers[q.handler];
				if (!fn) {
					return { id: q.id, handler: q.handler, ok: false, code: 'unknown_handler', error: 'no handler ' + String(q.handler) };
				}
				return Promise.resolve()
					.then(function () {
						return fn(q.req || {});
					})
					.then(function (res) {
						return { id: q.id, handler: q.handler, ok: true, res: res === undefined ? {} : res };
					});
			})
			.then(finish, function (e) {
				finish({ id: q.id, handler: q.handler, ok: false, error: String((e && e.message) || e) });
			});
	}

	function onAsk(data) {
		var q;
		try {
			q = JSON.parse(data);
		} catch (e) {
			return;
		}
		if (!q || !q.id) return;
		var now = Date.now();
		Object.keys(seen).forEach(function (k) {
			if (now - seen[k].at > KEEP) delete seen[k];
		});
		var s = seen[q.id];
		if (s) {
			if (s.answer) send(s.answer);
			return;
		}
		seen[q.id] = { at: now, answer: null };
		queue.push(q);
		next();
	}

	ready.then(function () {
		send({ kind: 'hello', ok: true, handlers: versions, failed: failed });
	});

	// The listener made when the EFB loads goes deaf later (measured live
	// 2026-12-31): a fresh one every 20 s, the old one dropped.
	var bus = null;
	function listen() {
		var old = bus;
		bus = RegisterViewListener('JS_LISTENER_COMM_BUS');
		bus.on(ASK, onAsk);
		if (old && old.unregister) {
			try {
				old.unregister();
			} catch (e) {
				/* the old one may be gone already */
			}
		}
	}
	listen();
	setInterval(listen, 20000);
})();
