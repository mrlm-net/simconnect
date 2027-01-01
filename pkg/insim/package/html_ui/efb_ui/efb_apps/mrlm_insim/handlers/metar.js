// Handler "metar" (version 1) of the in-sim add-on API: the METAR of any
// station, which SimConnect in MSFS 2024 cannot give (it has the weather
// at the aircraft only). A generic port of a bridge used in the sim since
// 2026-12 (GET_METAR_BY_IDENT, GET_METAR_BY_LATLON; units measured, MSFS
// 2024 SU4).
//
// req {"icao": "LKPR"} or {"lat", "lon"} (the nearest station); res
// {"icao", "raw", "wx": {"windDir" (true, null when variable), "windKt",
// "gustKt", "visM", "qnh" (hPa), "tempC", "dewC", "cavok"}}, null where the
// METAR has no value.
(function () {
	'use strict';
	// The EFB loads every script in its app folder itself, and the core
	// loads this file too: it runs once, and only once the core is there.
	if (!window.__mrlmInsim || !window.__mrlmInsim.once('metar')) return;
	// The simulator's "no value" in a METAR's numbers.
	var NONE = -2147483648;

	function num(x) {
		return typeof x === 'number' && x !== NONE && isFinite(x) ? x : null;
	}

	// The simulator's units are codes: wind 0 kt, 1 m/s, 2 km/h;
	// visibility 0 metres, 1 statute miles (measured, MSFS 2024 SU4).
	function decode(m) {
		var toKt = m.windSpeedUnits === 1 ? 1.94384 : m.windSpeedUnits === 2 ? 0.539957 : 1;
		var wind = num(m.windSpeed);
		var gust = num(m.gust);
		var vis = num(m.vis);
		if (vis !== null && m.visUnits === 1) vis = vis * 1609.34;
		if (m.cavok) vis = 10000;
		var qnh = num(m.altimeterQ);
		if (qnh === null && num(m.altimeterA) !== null) qnh = m.altimeterA * 33.8639;
		return {
			windDir: m.vrb ? null : num(m.windDir),
			windKt: wind === null ? null : wind * toKt,
			gustKt: gust === null ? null : gust * toKt,
			visM: vis,
			qnh: qnh,
			tempC: num(m.temp),
			dewC: num(m.dew),
			cavok: !!m.cavok,
		};
	}

	function answer(m) {
		if (!m || !m.metarString) throw new Error('no METAR');
		return { icao: String(m.icao || '').trim(), raw: String(m.metarString), wx: decode(m) };
	}

	window.__mrlmInsim.register('metar', 1, function (req) {
		if (req.icao) {
			return Coherent.call('GET_METAR_BY_IDENT', String(req.icao).toUpperCase()).then(answer);
		}
		var lat = Number(req.lat);
		var lon = Number(req.lon);
		if (!isFinite(lat) || !isFinite(lon) || req.lat === undefined || req.lon === undefined) {
			throw new Error('metar: icao, or lat and lon');
		}
		return Coherent.call('GET_METAR_BY_LATLON', lat, lon).then(answer);
	});
})();
