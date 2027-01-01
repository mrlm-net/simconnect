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
// load]}. The handler "ping" answers {"version", "handlers"}.
//
// Asks run one at a time, whatever their handler (a setup var such as BUS
// LOOKUP INDEX is not changed by another ask half way). An ask heard again
// with the same id is not run again: its answer, when there is one, is sent
// again.
(function () {
	'use strict';
	if (window.__mrlmInsim) return;

	var VERSION = 1;
	var ASK = 'mrlm.insim.ask';
	var ANSWER = 'mrlm.insim.answer';
	var KEEP = 60000;
	var LOAD_WAIT = 5000;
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
	window.__mrlmInsim = { register: register, version: VERSION };

	register('ping', 1, function () {
		return { version: VERSION, handlers: versions };
	});

	// Answers go out with Coherent.call: the listener's own call is never
	// answered in this sim version (measured 2026-12-30).
	function send(o) {
		o.version = VERSION;
		Coherent.call('COMM_BUS_SIMCONNECT_CALLBACK', ANSWER, JSON.stringify(o));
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
		function finish(a) {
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
