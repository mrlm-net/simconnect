// Handler "simvar" (version 1) of the in-sim add-on API: reads and writes
// simulator variables in the sim's JS, for variables SimConnect reads
// wrong (the C172's bus links: BUS LOOKUP INDEX, 150 ms, BUS CONNECTION
// ON:n, measured live 2027-01-01).
//
// req {"steps": [{"op": "get" | "set" | "wait", "var", "unit", "value",
// "ms"}]}, run in order; res {"values": [each get's value, in order]}. A
// bool reads as 1 or 0. A failed step rejects with "step N: ...".
(function () {
	'use strict';
	// The EFB loads every script in its app folder itself, and the core
	// loads this file too: it runs once, and only once the core is there.
	if (!window.__mrlmInsim || !window.__mrlmInsim.once('simvar')) return;
	var MAX_WAIT = 10000;

	function num(x) {
		if (typeof x === 'boolean') return x ? 1 : 0;
		var n = Number(x);
		if (isNaN(n)) throw new Error('not a number: ' + String(x));
		return n;
	}

	function run(req) {
		var steps = (req && req.steps) || [];
		var values = [];
		return new Promise(function (resolve, reject) {
			function from(i) {
				while (i < steps.length) {
					var s = steps[i] || {};
					var unit = s.unit || 'number';
					try {
						if (s.op === 'get') {
							values.push(num(SimVar.GetSimVarValue(String(s.var), unit)));
						} else if (s.op === 'set') {
							SimVar.SetSimVarValue(String(s.var), unit, Number(s.value) || 0);
						} else if (s.op === 'wait') {
							var ms = Math.max(0, Math.min(MAX_WAIT, Number(s.ms) || 0));
							var at = i + 1;
							setTimeout(function () {
								from(at);
							}, ms);
							return;
						} else {
							throw new Error('unknown op ' + String(s.op));
						}
					} catch (e) {
						reject(new Error('step ' + (i + 1) + ': ' + String((e && e.message) || e)));
						return;
					}
					i++;
				}
				resolve({ values: values });
			}
			from(0);
		});
	}

	window.__mrlmInsim.register('simvar', 1, run);
})();
