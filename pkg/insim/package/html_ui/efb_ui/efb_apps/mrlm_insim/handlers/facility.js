// Handlers "airport", "magvar" and "boundaries" (version 1 each) of the
// in-sim add-on API: the sim's facility data through its JS facility
// listener (JS_LISTENER_FACILITY). A generic port of a bridge used in the
// sim since 2026-12.
//
// "airport" req {"icao"}: res {"icao", "name", "city", "lat", "lon",
//   "altitude", "region", "iata", "towered", "transitionAlt",
//   "transitionLevel", "magvar", "magvarFrom", "runways": [...],
//   "frequencies": [...]}; names given as translation keys ("TT:...")
//   translated. Fields the sim does not give are left out.
// "magvar" req {"icao"}: res {"icao", "magvar" (east positive), "from":
//   "ils" | "airport"}.
// "boundaries" req {"lat", "lon", "radius" (metres, 20000 when left out)}:
//   res {"boundaries": [the sim's boundary records: id, name, designation,
//   type, minAlt, maxAlt, minAltType, maxAltType, topLeft, bottomRight,
//   vectors]}, at most 500, each id once; positions rounded to 5
//   decimals, empty fields (0, "") left out.
(function () {
	'use strict';
	// The EFB loads every script in its app folder itself, and the core
	// loads this file too: it runs once, and only once the core is there.
	if (!window.__mrlmInsim || !window.__mrlmInsim.once('facility')) return;
	var NONE = -2147483648;
	var AIRPORT_WAIT = 4000;
	var SEARCH_WAIT = 5000;
	var MAX_BOUNDARIES = 500;

	// Airports asked for (LOAD_AIRPORT), answered on the facility listener.
	var airportWait = {};
	var fac;
	// Ready when the listener says so, or after a second: a ready callback
	// may never fire (the CommBus one does not in MSFS 2024), while on()
	// works.
	var facReady = new Promise(function (resolve) {
		fac = RegisterViewListener('JS_LISTENER_FACILITY', resolve);
		setTimeout(resolve, 1000);
	});
	// Nearest searches asked (boundaries), answered on the facility listener
	// by session and search. The answer can come before SEARCH_NEAREST gives
	// its search id: it waits in searchEarly until claimed.
	var searchWait = {};
	var searchEarly = {};
	var listening = facReady.then(function () {
		fac.on('NearestSearchCompleted', function (r) {
			var key = r && r.sessionId + '/' + r.searchId;
			var w = searchWait[key];
			if (!w) {
				searchEarly[key] = r;
				return;
			}
			delete searchWait[key];
			w(r);
		});
		fac.on('SendAirport', function (a) {
			var key = a && a.icao ? String(a.icao).trim().slice(-4) : '';
			var w = airportWait[key];
			if (!w) return;
			delete airportWait[key];
			w.forEach(function (f) {
				f(a);
			});
		});
	});

	function num(x) {
		return typeof x === 'number' && x !== NONE && isFinite(x) ? x : null;
	}

	// A facility text as said: a translation key ("TT:...") through the
	// simulator's own translation, else as it is.
	function said(s) {
		s = s == null ? '' : String(s);
		if (s.indexOf('TT:') === 0 && window.Utils && typeof Utils.Translate === 'function') {
			var t = Utils.Translate(s);
			if (t && t !== s) return t;
		}
		return s;
	}

	// An airport's facility: its ICAO as the simulator writes it (type,
	// region, airport, ident: "A      LKPR ").
	function loadAirport(icao) {
		icao = String(icao || '').toUpperCase().trim();
		if (!icao) return Promise.reject(new Error('no icao'));
		return listening.then(function () {
			return new Promise(function (resolve, reject) {
				(airportWait[icao] = airportWait[icao] || []).push(resolve);
				setTimeout(function () {
					reject(new Error('no airport ' + icao));
				}, AIRPORT_WAIT);
				Coherent.call('LOAD_AIRPORT', 'A      ' + (icao + '     ').slice(0, 5));
			});
		});
	}

	// An airport's magnetic variation, east positive: its ILSs' (the
	// median), else the airport's. Its ILSs are the ones to trust: EDDM's
	// own says 2.7 W where its ILS says 3.4 E (measured, MSFS 2024 SU4).
	function magvarOf(a) {
		var ils = [];
		(a.runways || []).forEach(function (r) {
			[r.primaryILSFrequency, r.secondaryILSFrequency].forEach(function (f) {
				if (f && f.freqMHz > 0 && typeof f.magvar === 'number') ils.push(f.magvar);
			});
		});
		if (ils.length) {
			ils.sort(function (x, y) {
				return x - y;
			});
			return { magvar: ils[Math.floor(ils.length / 2)], from: 'ils' };
		}
		return { magvar: num(a.magvar), from: 'airport' };
	}

	// pick copies into out the keys of o that have the type given per key
	// ('n' a number with a value, 's' a string, 'b' a boolean): a field of
	// another type is left out, so the Go side's types always fit.
	function pick(o, types, out) {
		out = out || {};
		Object.keys(types).forEach(function (k) {
			var v = o && o[k];
			var t = types[k];
			if (t === 'n' && num(v) !== null) out[k] = v;
			else if (t === 's' && typeof v === 'string') out[k] = v.trim();
			else if (t === 'b' && typeof v === 'boolean') out[k] = v;
		});
		return out;
	}

	function ilsOut(f) {
		return f && f.freqMHz > 0 ? pick(f, { name: 's', freqMHz: 'n', magvar: 'n', icao: 's' }) : undefined;
	}

	function airportOut(a, icao) {
		var out = pick(a, { lat: 'n', lon: 'n', altitude: 'n', region: 's', iata: 's', towered: 'b', transitionAlt: 'n', transitionLevel: 'n' });
		var m = magvarOf(a);
		out.icao = icao;
		out.name = said(a.name);
		out.city = said(a.city);
		if (m.magvar !== null) {
			out.magvar = m.magvar;
			out.magvarFrom = m.from;
		}
		out.runways = (a.runways || []).map(function (r) {
			var o = pick(r, { designation: 's', direction: 'n', latitude: 'n', longitude: 'n', elevation: 'n', length: 'n', width: 'n', surface: 'n' });
			var p = ilsOut(r.primaryILSFrequency);
			var s = ilsOut(r.secondaryILSFrequency);
			if (p) o.primaryILS = p;
			if (s) o.secondaryILS = s;
			return o;
		});
		out.frequencies = (a.frequencies || []).map(function (f) {
			var o = pick(f, { freqMHz: 'n', type: 'n', icao: 's' });
			o.name = said(f.name);
			return o;
		});
		return out;
	}

	// The airspaces (the simulator's boundaries: classes, control zones,
	// restricted areas) within radius metres of lat, lon: a fresh nearest
	// search session each time (its results are only what changed). Up to
	// MAX_BOUNDARIES (a 50 km search over Czechia held 375; at 60 the
	// Ruzyne CTR was left out), each id once (a search can list one several
	// times). done runs once: the answer, a late answer after the timeout,
	// or an early one claimed.
	function boundariesAt(lat, lon, radius) {
		return listening
			.then(function () {
				return timed(Coherent.call('START_NEAREST_SEARCH_SESSION', 5), SEARCH_WAIT, 'no nearest search session');
			})
			.then(function (session) {
				return new Promise(function (resolve, reject) {
					var key;
					var finished = false;
					var t = setTimeout(function () {
						if (finished) return;
						finished = true;
						delete searchWait[key];
						reject(new Error('no boundary search answer'));
					}, SEARCH_WAIT);
					function done(r) {
						if (finished) return;
						finished = true;
						clearTimeout(t);
						var seen = {};
						resolve(
							(r.added || []).filter(function (b) {
								if (!b || seen[b.id]) return false;
								seen[b.id] = true;
								return true;
							})
						);
					}
					Coherent.call('SEARCH_NEAREST', session, lat, lon, radius, MAX_BOUNDARIES).then(function (search) {
						key = session + '/' + search;
						var r = searchEarly[key];
						if (r) {
							delete searchEarly[key];
							done(r);
							return;
						}
						if (!finished) searchWait[key] = done;
					}, function (e) {
						if (finished) return;
						finished = true;
						clearTimeout(t);
						reject(e);
					});
				});
			});
	}

	// timed is p, or a rejection with what after ms: a sim call that is never
	// answered does not hold the ask.
	function timed(p, ms, what) {
		return new Promise(function (resolve, reject) {
			var t = setTimeout(function () {
				reject(new Error(what));
			}, ms);
			Promise.resolve(p).then(
				function (v) {
					clearTimeout(t);
					resolve(v);
				},
				function (e) {
					clearTimeout(t);
					reject(e);
				}
			);
		});
	}

	// at5 is x rounded to 5 decimals (about 1 m of latitude), null when x is
	// no number. The sim's doubles carry 15 digits: a 231-boundary answer
	// near LOWI was 3.9 MB of JSON before.
	function at5(x) {
		return num(x) === null ? null : Math.round(x * 1e5) / 1e5;
	}

	// put sets out[k] to v unless v is empty (null, 0, ''): the Go side
	// reads a missing field as its zero, the same value, in fewer bytes.
	function put(out, k, v) {
		if (v === null || v === undefined || v === 0 || v === '') return;
		out[k] = v;
	}

	function latLongOut(p) {
		var o = {};
		put(o, 'lat', at5(p && p.lat));
		put(o, 'long', at5(p && p.long));
		return o;
	}

	// boundaryOut is a boundary record as pkg/airspace reads it: positions
	// to 5 decimals, empty fields left out, the sim's "__Type" dropped.
	function boundaryOut(b) {
		var o = { id: b.id };
		put(o, 'name', typeof b.name === 'string' ? b.name : null);
		put(o, 'designation', typeof b.designation === 'string' ? b.designation : null);
		['type', 'minAlt', 'maxAlt', 'minAltType', 'maxAltType'].forEach(function (k) {
			put(o, k, num(b[k]));
		});
		o.topLeft = latLongOut(b.topLeft);
		o.bottomRight = latLongOut(b.bottomRight);
		o.vectors = (b.vectors || []).map(function (v) {
			var w = {};
			put(w, 'type', num(v.type));
			put(w, 'originId', num(v.originId));
			put(w, 'lat', at5(v.lat));
			put(w, 'lon', at5(v.lon));
			put(w, 'radius', num(v.radius));
			return w;
		});
		return o;
	}

	var reg = window.__mrlmInsim.register;
	reg('airport', 1, function (req) {
		var icao = String(req.icao || '').toUpperCase().trim();
		return loadAirport(icao).then(function (a) {
			return airportOut(a, icao);
		});
	});
	reg('magvar', 1, function (req) {
		var icao = String(req.icao || '').toUpperCase().trim();
		return loadAirport(icao).then(function (a) {
			var m = magvarOf(a);
			if (m.magvar === null) throw new Error('no magnetic variation for ' + icao);
			return { icao: icao, magvar: m.magvar, from: m.from };
		});
	});
	reg('boundaries', 1, function (req) {
		var lat = Number(req.lat);
		var lon = Number(req.lon);
		if (req.lat === undefined || req.lon === undefined || !isFinite(lat) || !isFinite(lon)) {
			throw new Error('boundaries: lat and lon');
		}
		var radius = Number(req.radius) > 0 ? Number(req.radius) : 20000;
		return boundariesAt(lat, lon, radius).then(function (bs) {
			return { boundaries: bs.map(boundaryOut) };
		});
	});
})();
