// Handler "weather" (version 1) of the in-sim add-on API: the sim's weather
// presets. SimConnect in MSFS 2024 cannot set the weather; the sim's own
// weather panel does it through its UI store (JS_LISTENER_WEATHER:
// ASK_WEATHER_LIST, then CUSTOM_WEATHER_PRESET_CHANGED with the preset's
// index, 0 being live weather).
//
// req {"list": true}: res {"presets": [{"index", "name", "live"}]}.
// req {"preset": "CLEAR_SKY" | "LIVE" | a part of a preset's name}: the
// first preset whose name holds it (LIVE: live weather) is applied; res
// {"index", "name"}.
(function () {
	'use strict';
	// The EFB loads every script in its app folder itself, and the core
	// loads this file too: it runs once, and only once the core is there.
	if (!window.__mrlmInsim || !window.__mrlmInsim.once('weather')) return;
	var WAIT = 3000;

	// The weather listener, from the sim's UI library: the export that
	// registers JS_LISTENER_WEATHER (its minified name changes with updates).
	var listener = null;
	function weather() {
		if (listener) return listener;
		listener = import('coui://html_UI/Global/lib.js').then(function (lib) {
			var reg = null;
			Object.keys(lib).forEach(function (k) {
				var f = lib[k];
				if (!reg && typeof f === 'function' && String(f).indexOf('JS_LISTENER_WEATHER') >= 0) reg = f;
			});
			if (!reg) throw new Error('no weather listener in this sim version');
			return new Promise(function (resolve) {
				var l = reg(function () {
					resolve(l);
				});
				setTimeout(function () {
					resolve(l);
				}, WAIT);
			}).then(function (l) {
				l.on('SetWeatherList', function (list) {
					var w = waiting;
					waiting = [];
					w.forEach(function (f) {
						f(list || []);
					});
				});
				return l;
			});
		});
		listener.catch(function () {
			listener = null; // tried again with the next ask
		});
		return listener;
	}

	// The presets as the sim lists them now: one SetWeatherList handler,
	// answering the asks waiting.
	var waiting = [];
	function presets(l) {
		return new Promise(function (resolve, reject) {
			waiting.push(resolve);
			l.trigger('ASK_WEATHER_LIST');
			setTimeout(function () {
				reject(new Error('the sim gave no weather list'));
			}, WAIT);
		});
	}

	function handle(req) {
		return weather().then(function (l) {
			return presets(l).then(function (list) {
				if (req.list) {
					return {
						presets: list.map(function (w) {
							return { index: w.index, name: String(w.name || ''), live: !!w.live };
						}),
					};
				}
				var want = String(req.preset || '').toUpperCase();
				if (!want) throw new Error('no preset asked');
				var hit = null;
				list.forEach(function (w) {
					if (!hit && (want === 'LIVE' ? w.live : String(w.name || '').toUpperCase().indexOf(want) >= 0)) hit = w;
				});
				if (!hit) throw new Error('no weather preset ' + want);
				l.trigger('CUSTOM_WEATHER_PRESET_CHANGED', hit.index);
				return { index: hit.index, name: String(hit.name || '') };
			});
		});
	}

	window.__mrlmInsim.register('weather', 1, handle);
})();
