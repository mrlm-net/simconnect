// Runs the in-sim core (mrlm_insim.js) and the facility handler in node,
// for the Go tests: the sim's calls are stubbed, the nearest search answers
// with the raw boundary records of rawFile, and a test handler "echo"
// answers {"s": req.s repeated req.n times}. Each ask of asksFile (a JSON
// array of ask strings) is heard twice (the second a resend); every
// message the core sends is printed as one JSON array on stdout.
//
// node core.js <app dir> <asks file> <raw boundaries file>
'use strict';
var fs = require('fs');
var path = require('path');
var vm = require('vm');

var appDir = process.argv[2];
var asks = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
var raw = JSON.parse(fs.readFileSync(process.argv[4], 'utf8'));
var sent = [];
var listeners = {};

function fire(name, ev, data) {
	(listeners[name + '/' + ev] || []).forEach(function (f) {
		f(data);
	});
}

global.window = global;
global.Coherent = {
	call: function (name, a, b) {
		if (name === 'COMM_BUS_SIMCONNECT_CALLBACK') {
			sent.push(b);
			return Promise.resolve();
		}
		if (name === 'START_NEAREST_SEARCH_SESSION') return Promise.resolve(3);
		if (name === 'SEARCH_NEAREST') {
			setTimeout(function () {
				fire('JS_LISTENER_FACILITY', 'NearestSearchCompleted', { sessionId: 3, searchId: 9, added: raw });
			}, 5);
			return Promise.resolve(9);
		}
		return Promise.reject(new Error('no ' + name));
	},
};
global.RegisterViewListener = function (name, ready) {
	if (ready) setTimeout(ready, 0);
	return {
		on: function (ev, fn) {
			(listeners[name + '/' + ev] = listeners[name + '/' + ev] || []).push(fn);
		},
		unregister: function () {},
	};
};
global.setInterval = function () {
	return 0;
};
global.document = {
	currentScript: null,
	createElement: function () {
		return {};
	},
	head: {
		appendChild: function (s) {
			var m = /handlers\/(\w+)\.js$/.exec(s.src);
			setTimeout(function () {
				if (m && m[1] === 'facility') {
					vm.runInThisContext(fs.readFileSync(path.join(appDir, 'handlers', 'facility.js'), 'utf8'));
					s.onload();
				} else {
					s.onerror();
				}
			}, 0);
		},
	},
};

vm.runInThisContext(fs.readFileSync(path.join(appDir, 'mrlm_insim.js'), 'utf8'));
window.__mrlmInsim.register('echo', 1, function (req) {
	return { s: new Array(req.n + 1).join(req.s) };
});

function hearAll() {
	asks.forEach(function (q) {
		fire('JS_LISTENER_COMM_BUS', 'mrlm.insim.ask', q);
	});
}
setTimeout(hearAll, 50);
setTimeout(hearAll, 500);
setTimeout(function () {
	process.stdout.write(JSON.stringify(sent));
	process.exit(0);
}, 900);
