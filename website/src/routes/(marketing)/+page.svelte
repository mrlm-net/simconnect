<script lang="ts">
	import { base } from '$app/paths';
	import { onMount } from 'svelte';
	import Prism from 'prismjs';
	import 'prismjs/components/prism-go';
	import SeoHead from '$lib/components/seo/SeoHead.svelte';
	import JsonLd from '$lib/components/seo/JsonLd.svelte';
	import { siteConfig } from '$lib/config/site.js';

	let { data } = $props();

	let copied = $state('');
	// The radar's moving traffic is SMIL, which the global reduced-motion rule
	// does not reach: leave it out for readers who asked for less motion.
	let motion = $state(true);

	onMount(() => {
		const q = window.matchMedia('(prefers-reduced-motion: reduce)');
		motion = !q.matches;
		const on = (e: MediaQueryListEvent) => (motion = !e.matches);
		q.addEventListener('change', on);
		return () => q.removeEventListener('change', on);
	});

	const installCommand = 'go get github.com/mrlm-net/simconnect';
	// From the repository root: the map is its own module, -C runs it from its folder.
	const runMap = 'go run -C cmd/airport-map .';

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			copied = text;
			setTimeout(() => {
				if (copied === text) copied = '';
			}, 2000);
		} catch {
			// clipboard not available
		}
	}

	const atcCode = `w := world.New(world.Options{OnTransmission: say})
go w.Run(ctx)
w.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}})

// The player works tower; the AI keeps the rest.
w.SetStaffed([]world.StaffedStation{
    {ICAO: "LKPR", Position: "tower", Mode: "safetynet"},
})

// A button in your game:
w.Clear(id, "takeoff")`;

	const vfrCode = `a := vfr.ParseLevel("fun").Assists()
rwy, _ := vfr.RunwayFor(layout, "24")

// Start the player 3 NM out on final, airborne.
vfr.Place(client, vfr.OnFinal(rwy, 3, 70), 0)

td := vfr.NewTouchdownDetector(rwy)
// each sample:
if td.Feed(sample) == vfr.EventFinal {
    r, _, _ := td.Result()
    score(r.RateFPM, r.CentrelineM, r.Bounces, a)
}`;

	const managerCode = `mgr := manager.New("Instructor",
    manager.WithAutoReconnect(true),
)

mgr.OnConnectionStateChange(
    func(old, current manager.ConnectionState) {
        fmt.Printf("%s -> %s\\n", old, current)
    },
)

mgr.Start()`;

	const hl = (code: string) => Prism.highlight(code, Prism.languages['go'], 'go');
	const samples = [
		{ label: 'An ATC game', file: 'tower.go', html: hl(atcCode), href: `${base}/docs/game-atc` },
		{ label: 'A landing challenge', file: 'landing.go', html: hl(vfrCode), href: `${base}/docs/game-vfr` },
		{ label: 'A rig that stays connected', file: 'rig.go', html: hl(managerCode), href: `${base}/docs/game-rigs` }
	];

	// Icon paths: 24×24, stroke 1.75
	const games = [
		{
			title: 'ATC games',
			pkg: 'pkg/traffic/world',
			description: 'The player is the tower, ground or approach. Staffed stations, clearances, alerts, a safety net, a scored game, network play.',
			href: `${base}/docs/game-atc`,
			icon: '<path d="M12 2v4M5 22l2-8h10l2 8"/><path d="M8 14 7 6h10l-1 8"/><path d="M9 10h6"/>'
		},
		{
			title: 'VFR challenges',
			pkg: 'pkg/vfr',
			description: 'Fun flights, circuits and landing challenges on three difficulty levels: routes, guidance, spawns on final, touchdown metrics.',
			href: `${base}/docs/game-vfr`,
			icon: '<path d="M3 20h18"/><path d="M5 16c4-1 6-5 8-10l2 1-1 4 5 1"/><circle cx="18" cy="5" r="2"/>'
		},
		{
			title: 'Scored flights',
			pkg: 'pkg/flight',
			description: 'Record every frame, judge the flight with findings and a score, mark the milestones, race the ghost of your best landing.',
			href: `${base}/docs/game-scoring`,
			icon: '<path d="M8 21h8M12 17v4"/><path d="M7 4h10v5a5 5 0 0 1-10 0V4z"/><path d="M17 5h3v2a3 3 0 0 1-3 3M7 5H4v2a3 3 0 0 0 3 3"/>'
		},
		{
			title: 'A living airport',
			pkg: 'pkg/traffic',
			description: 'Scheduled airline and GA traffic with its own ATC at any airport, scripted scenarios, MAYDAYs and rescue vehicles.',
			href: `${base}/docs/game-living-airport`,
			icon: '<path d="M2 12h20"/><path d="M12 2a15 15 0 0 1 0 20M12 2a15 15 0 0 0 0 20"/><circle cx="12" cy="12" r="10"/>'
		},
		{
			title: 'Films & spotting',
			pkg: 'pkg/camera',
			description: 'Drone moves on any aircraft, a spotting director that films the airport by itself, scripted camera scenes.',
			href: `${base}/docs/game-films`,
			icon: '<rect x="2" y="6" width="14" height="12" rx="2"/><path d="m16 10 6-3v10l-6-3"/>'
		},
		{
			title: 'Rigs & instructor panels',
			pkg: 'pkg/systems · pkg/failures',
			description: 'Read the cockpit by generic name, fail an engine, set the radios, spawn the next guest on final, bind the rig\u2019s buttons.',
			href: `${base}/docs/game-rigs`,
			icon: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/><path d="M7 8h2M7 11h4M14 8h3v3h-3z"/>'
		}
	];

	// What the traffic says, quoted from the docs' examples.
	const radio = [
		['DEL', 'DOBE 7D departure, runway 06, climb via SID to 4000 feet'],
		['APP', 'number 2, for spacing reduce speed to 180 knots'],
		['CREW', 'Praha Radar, CSA123, flight level 370'],
		['APP', 'cleared direct to PR512'],
		['TWR', 'cleared for immediate take-off'],
		['DEP', 'expedite climb to FL 120'],
		['APP', 'turn left heading 270'],
		['TWR', 'cleared to land, traffic departing ahead'],
		['GND', 'contact Ruzyne Tower 134.56'],
		['ATC', 'squawk 4521']
	];

	// From dreambuiltsim.com ("Meet the rig").
	const rigPanel = ['BATTERY', 'BEACON', 'NAV', 'STROBE', 'FUEL PUMP'];
	const rigSpec = [
		['Aircraft', 'Cessna 172, glass cockpit'],
		['Controls', 'MOZA yoke, WINWING Orion pedals'],
		['Displays', 'three ASUS monitors, two touchscreens'],
		['Instructor', 'tablet panel on simconnect']
	];

	const features = [
		{ title: 'Zero dependencies', description: 'Standard library only. Nothing to audit or update.' },
		{ title: 'Fully typed', description: 'Dedicated structs, enums and typed constants throughout.' },
		{ title: 'Auto-reconnect', description: 'The manager survives simulator restarts and reports its state.' },
		{ title: 'Ready-made datasets', description: 'Aircraft, environment, facilities and traffic definitions.' },
		{ title: 'Runs offline', description: 'Test the traffic World without the simulator, faster than real time.' },
		{ title: 'MSFS 2020 & 2024', description: 'Both simulator generations, out of the box.' }
	];

	const quickLinks = [
		{ title: 'Build games', description: 'The guides: ATC, VFR, scoring, traffic, films, rigs.', href: `${base}/docs/games` },
		{ title: 'Getting started', description: 'Install, connect and read your first SimVar.', href: `${base}/docs/getting-started` },
		{ title: 'Airport map', description: 'The main example: layout, traffic, approach and tower.', href: `${base}/docs/examples` },
		{ title: 'Traffic overview', description: 'The engine behind a living airport, page by page.', href: `${base}/docs/traffic-overview` }
	];
</script>

<SeoHead
	{siteConfig}
	title="SimConnect Go SDK — build sim games, ATC games and cockpit rigs for MSFS"
	description="A Go SDK for Microsoft Flight Simulator 2020 and 2024: ATC games, VFR challenges, living airports, flight scoring, films and cockpit rigs on a typed, zero-dependency SimConnect wrapper."
	path="/"
/>
<JsonLd
	schema={{
		'@context': 'https://schema.org',
		'@type': 'WebSite',
		name: siteConfig.title,
		url: `${siteConfig.url}${siteConfig.basePath}/`,
		description: siteConfig.description
	}}
/>
<JsonLd
	schema={{
		'@context': 'https://schema.org',
		'@type': 'SoftwareSourceCode',
		name: siteConfig.title,
		description: siteConfig.description,
		codeRepository: siteConfig.repoUrl,
		programmingLanguage: 'Go',
		runtimePlatform: 'Windows',
		license: `${siteConfig.repoUrl}/blob/main/LICENSE`,
		creator: { '@type': 'Organization', name: siteConfig.maker.name, url: siteConfig.maker.url }
	}}
/>

{#snippet arrow()}
	<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
{/snippet}

{#snippet external()}
	<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6M15 3h6v6M10 14 21 3" /></svg>
{/snippet}

{#snippet command(text: string, label: string, dark = false)}
	<div class="cmd" class:cmd-dark={dark}>
		<code><span class="prompt">$&nbsp;</span>{text}</code>
		<button onclick={() => copy(text)} aria-label={label} title="Copy to clipboard" class:ok={copied === text}>
			<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				{#if copied === text}
					<polyline points="20 6 9 17 4 12" />
				{:else}
					<rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
				{/if}
			</svg>
		</button>
	</div>
{/snippet}

<!-- Hero: night ops -->
<section class="hero relative overflow-hidden px-6 pt-14 pb-0 sm:pt-20">
	<div class="grid-bg" aria-hidden="true"></div>
	<div class="relative mx-auto grid max-w-6xl items-center gap-10 lg:grid-cols-[1.05fr_1fr] [&>*]:min-w-0">
		<div class="pb-6 lg:pb-16">
			<div class="mb-6 flex flex-wrap gap-2">
				<span class="hpill"><span class="live"></span>Go SDK for Microsoft Flight Simulator 2020 &amp; 2024</span>
			</div>
			<h1 class="mb-5 text-4xl leading-[1.05] font-semibold tracking-tight sm:text-6xl">
				Build sim games<br />that feel <span class="glow-word">alive</span>.
			</h1>
			<p class="mb-8 max-w-xl text-base leading-relaxed sm:text-lg" style="color: #b7c3d1;">
				ATC games, VFR challenges, living airports and cockpit rigs, on a
				<span style="color: #e8eef5;">typed, zero-dependency</span> Go SDK over SimConnect.dll.
				Traffic with its own ATC, scoring, a camera director: the simulator side is done.
			</p>
			<div class="mb-8 flex flex-wrap gap-3">
				<a href="{base}/docs/games" class="hbtn hbtn-primary">Build a game {@render arrow()}</a>
				<a href="{base}/docs/getting-started" class="hbtn">Get started</a>
				<a href="{base}/docs/showcase" class="hbtn">Showcase</a>
			</div>
			<div class="max-w-xl">{@render command(installCommand, 'Copy install command', true)}</div>
			<div class="mt-4 flex flex-wrap gap-2">
				{#if data.release}
					<a href="{siteConfig.repoUrl}/releases/latest" target="_blank" rel="noopener noreferrer" class="hpill"><span class="mono">{data.release}</span> current</a>
				{/if}
				<a href="https://pkg.go.dev/github.com/mrlm-net/simconnect" target="_blank" rel="noopener noreferrer" class="hpill">Go reference</a>
				{#if data.milestone}
					<a href="{siteConfig.repoUrl}/milestone/{data.milestone.number}" target="_blank" rel="noopener noreferrer" class="hpill">upcoming <span class="mono">{data.milestone.title}</span></a>
				{/if}
				<a href="{siteConfig.maker.url}" target="_blank" rel="noopener noreferrer" class="hpill">made by <strong style="color: #e8eef5;">{siteConfig.maker.name}</strong></a>
			</div>
		</div>

		<!-- The scope: a runway, a circuit, an arrival on final, a departure, an overflight -->
		<div class="scope-wrap relative mx-auto w-full max-w-[520px] pb-10 lg:pb-16">
			<svg class="scope" viewBox="0 0 400 400" role="img" aria-label="A radar scope: an arrival on final, a departure climbing out, a Cessna in the circuit and an overflight">
				<defs>
					<radialGradient id="scope-bg" cx="50%" cy="50%" r="50%">
						<stop offset="0%" stop-color="#0f2230" />
						<stop offset="100%" stop-color="#060b10" />
					</radialGradient>
					<linearGradient id="sweep-grad" x1="0" y1="0" x2="1" y2="0">
						<stop offset="0%" stop-color="#5ee0c1" stop-opacity="0" />
						<stop offset="100%" stop-color="#5ee0c1" stop-opacity="0.38" />
					</linearGradient>
					<clipPath id="scope-clip"><circle cx="200" cy="200" r="192" /></clipPath>
				</defs>

				<circle cx="200" cy="200" r="196" fill="url(#scope-bg)" stroke="#1f3b4b" stroke-width="2" />
				<g clip-path="url(#scope-clip)">
					<g class="rings" fill="none" stroke="#1d3a49" stroke-width="1">
						<circle cx="200" cy="200" r="64" />
						<circle cx="200" cy="200" r="128" />
						<circle cx="200" cy="200" r="192" />
						<path d="M200 4v392M4 200h392" stroke-dasharray="2 6" />
					</g>

					<!-- Runway 06/24 and the final for 24 -->
					<g transform="rotate(-26 200 200)">
						<line x1="262" y1="200" x2="392" y2="200" stroke="#2c5566" stroke-width="1" stroke-dasharray="6 5" />
						<rect x="140" y="197" width="120" height="6" rx="1" fill="#9fb3c2" />
						<path d="M110 200 v40 h180 v-40" fill="none" stroke="#2a4a5a" stroke-width="1" stroke-dasharray="3 4" />
						<text x="268" y="194" fill="#6f8ea0" font-size="8" class="rwy-label">24</text>
						<text x="122" y="194" fill="#6f8ea0" font-size="8" class="rwy-label">06</text>
					</g>

					<!-- The sweep -->
					<g class="sweep">
						<path d="M200 200 L392 200 A192 192 0 0 0 366 104 Z" fill="url(#sweep-grad)" />
						<line x1="200" y1="200" x2="392" y2="200" stroke="#5ee0c1" stroke-opacity="0.8" stroke-width="1.2" />
					</g>

					<!-- Traffic -->
					{#if motion}
						<g class="blip arr">
							<rect x="-3" y="-3" width="6" height="6" />
							<text x="7" y="-6">CSA123</text>
							<text x="7" y="3" class="sub">A320 · ILS 24</text>
							<animateMotion dur="16s" repeatCount="indefinite" path="M372 116 L254 174 L170 215" keyPoints="0;0.7;1" keyTimes="0;0.8;1" calcMode="linear" />
						</g>
						<g class="blip dep">
							<rect x="-3" y="-3" width="6" height="6" />
							<text x="7" y="-6">RYR1527</text>
							<text x="7" y="3" class="sub">B738 · climbing</text>
							<animateMotion dur="14s" begin="-5s" repeatCount="indefinite" path="M254 174 L146 226 Q70 262 52 330 L40 400" calcMode="linear" />
						</g>
						<g class="blip vfr">
							<circle r="3" />
							<text x="7" y="-5">C172</text>
							<text x="7" y="4" class="sub">circuit · 1000 ft</text>
							<animateMotion dur="22s" repeatCount="indefinite" path="M117 189 L 278 111 L296 148 L135 226 Z" calcMode="linear" />
						</g>
						<g class="blip ovf">
							<rect x="-2.5" y="-2.5" width="5" height="5" transform="rotate(45)" />
							<text x="7" y="-5">FL370</text>
							<animateMotion dur="30s" begin="-12s" repeatCount="indefinite" path="M-10 70 L410 150" calcMode="linear" />
						</g>
					{:else}
						<g class="blip arr" transform="translate(300 151)"><rect x="-3" y="-3" width="6" height="6" /><text x="7" y="-6">CSA123</text><text x="7" y="3" class="sub">A320 · ILS 24</text></g>
						<g class="blip dep" transform="translate(110 244)"><rect x="-3" y="-3" width="6" height="6" /><text x="7" y="-6">RYR1527</text><text x="7" y="3" class="sub">B738 · climbing</text></g>
						<g class="blip vfr" transform="translate(220 140)"><circle r="3" /><text x="7" y="-5">C172</text><text x="7" y="4" class="sub">circuit · 1000 ft</text></g>
						<g class="blip ovf" transform="translate(160 100)"><rect x="-2.5" y="-2.5" width="5" height="5" transform="rotate(45)" /><text x="7" y="-5">FL370</text></g>
					{/if}
				</g>
				<circle cx="200" cy="200" r="2.5" fill="#5ee0c1" />
			</svg>
			<div class="scope-tag mono" aria-hidden="true">LKPR · RWY 24 · TWR</div>
		</div>
	</div>

	<!-- The frequency -->
	<div class="ticker relative" role="marquee" aria-label="What the traffic says on the radio">
		<div class="ticker-track">
			{#each [0, 1] as copyIndex (copyIndex)}
				<ul class="ticker-list" aria-hidden={copyIndex === 1 ? 'true' : undefined}>
					{#each radio as [who, line] (line)}
						<li><span class="who">{who}</span>&ldquo;{line}&rdquo;</li>
					{/each}
				</ul>
			{/each}
		</div>
	</div>
</section>

<!-- What will you build? -->
<section class="px-6 py-20" aria-labelledby="games-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">Games first</p>
		<h2 id="games-heading" class="mb-3 text-2xl font-semibold tracking-tight sm:text-4xl" style="color: var(--text);">What will you build?</h2>
		<p class="mb-10 max-w-2xl text-sm leading-relaxed sm:text-base" style="color: var(--text-2);">
			Each guide walks through one kind of game and links the reference pages. You write the game; the SDK does the simulator side.
		</p>
		<div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
			{#each games as g (g.title)}
				<a href={g.href} class="game card group flex flex-col p-6">
					<div class="mb-4 flex items-center justify-between">
						<span class="icon">
							<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">{@html g.icon}</svg>
						</span>
						<span class="go" style="color: var(--text-3);">{@render arrow()}</span>
					</div>
					<h3 class="mb-2 text-lg font-semibold" style="color: var(--text);">{g.title}</h3>
					<p class="mb-5 text-sm leading-relaxed" style="color: var(--text-2);">{g.description}</p>
					<span class="mono mt-auto text-xs" style="color: var(--text-3);">{g.pkg}</span>
				</a>
			{/each}
		</div>
	</div>
</section>

<!-- See it running -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="map-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">See it running</p>
		<h2 id="map-heading" class="mb-3 text-2xl font-semibold tracking-tight sm:text-4xl" style="color: var(--text);">A whole airport, worked by its own ATC</h2>
		<p class="mb-8 max-w-2xl text-sm leading-relaxed sm:text-base" style="color: var(--text-2);">
			The airport map is built only on the SDK: the ground layout as SimConnect reports it, taxi routing, scheduled airlines, the landing sequence, the tower and the radio. It runs the ATC game too. Try a feature here before you write code for it.
		</p>
		<div class="grid gap-4 lg:grid-cols-[1.6fr_1fr] [&>*]:min-w-0">
			<a href="{base}/docs/examples" class="shot card block overflow-hidden">
				<img src="{base}/docs/images/airport-map/ui-traffic.png" alt="The airport map at LKPR: the status strip, a departure selected, the traffic list" class="block h-full w-full object-cover object-left-top" loading="lazy" />
			</a>
			<div class="grid gap-4">
				<a href="{base}/docs/examples" class="shot card block overflow-hidden">
					<img src="{base}/docs/images/airport-map/ui-sequence.png" alt="The airport map's landing sequence" class="block w-full" loading="lazy" />
				</a>
				<a href="{base}/docs/examples" class="shot card block overflow-hidden">
					<img src="{base}/docs/images/airport-map/ui-radio.png" alt="The airport map's radio log" class="block w-full" loading="lazy" />
				</a>
			</div>
		</div>
		<div class="mt-6 flex flex-col gap-4 sm:flex-row sm:items-center">
			<div class="sm:w-96">{@render command(runMap, 'Copy the command that runs the airport map')}</div>
			<a href="{base}/docs/examples" class="btn">Tour the map {@render arrow()}</a>
		</div>
	</div>
</section>

<!-- Showcase: the DreamBuiltSim rig -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="showcase-heading">
	<div class="mx-auto max-w-6xl">
		<div class="rig card overflow-hidden">
			<div class="grid lg:grid-cols-[1.1fr_1fr] [&>*]:min-w-0">
				<div class="p-8 sm:p-10">
					<p class="eyebrow mb-3">Built with simconnect</p>
					<h2 id="showcase-heading" class="mb-4 text-2xl font-semibold tracking-tight sm:text-4xl" style="color: var(--text);">
						A Cessna 172 cockpit rig in Prague
					</h2>
					<p class="mb-6 max-w-xl text-sm leading-relaxed sm:text-base" style="color: var(--text-2);">
						The DreamBuiltSim rig is a glass-cockpit Cessna 172 simulator on Microsoft Flight Simulator, with a tablet instructor panel served from the sim PC and built on this SDK. Rent it in Prague, bring it to an event, or have one built.
					</p>
					<dl class="mb-8 grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
						{#each rigSpec as [k, v] (k)}
							<div>
								<dt class="eyebrow">{k}</dt>
								<dd style="color: var(--text);">{v}</dd>
							</div>
						{/each}
					</dl>
					<div class="flex flex-wrap gap-3">
						<a href="{base}/docs/showcase" class="btn btn-primary">Read the showcase {@render arrow()}</a>
						<a href={siteConfig.maker.url} target="_blank" rel="noopener noreferrer" class="btn">dreambuiltsim.com {@render external()}</a>
					</div>
				</div>
				<div class="panel flex flex-col justify-center gap-6 p-8 sm:p-10" aria-hidden="true">
					<div class="panel-label mono">SWITCH PANEL</div>
					<div class="grid grid-cols-3 gap-3 sm:grid-cols-5">
						{#each rigPanel as name, i (name)}
							<div class="annun" style="animation-delay: {i * 0.6}s;">
								<span class="lamp"></span>
								<span class="mono">{name}</span>
							</div>
						{/each}
					</div>
					<div class="pfd">
						<div class="horizon"></div>
						<div class="pfd-mark"></div>
						<div class="pfd-tape left mono">90<br /><span>KT</span></div>
						<div class="pfd-tape right mono">1000<br /><span>FT</span></div>
					</div>
				</div>
			</div>
		</div>
	</div>
</section>

<!-- Code -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="code-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">A few lines each</p>
		<h2 id="code-heading" class="mb-3 text-2xl font-semibold tracking-tight sm:text-4xl" style="color: var(--text);">From idea to playable</h2>
		<p class="mb-10 max-w-2xl text-sm leading-relaxed sm:text-base" style="color: var(--text-2);">
			The tower handed to the player, a landing judged, a rig that reconnects by itself.
		</p>
		<div class="grid gap-4 lg:grid-cols-3 [&>*]:min-w-0">
			{#each samples as s (s.label)}
				<div class="card flex flex-col overflow-hidden">
					<div class="flex items-center justify-between px-4 py-2.5" style="border-bottom: 1px solid var(--border); background: var(--surface-2);">
						<span class="eyebrow">{s.label}</span>
						<span class="eyebrow">{s.file}</span>
					</div>
					<pre class="code flex-1"><code class="language-go">{@html s.html}</code></pre>
					<a href={s.href} class="code-link flex items-center gap-2 px-4 py-2.5 text-sm">Read the guide {@render arrow()}</a>
				</div>
			{/each}
		</div>
	</div>
</section>

<!-- Under the hood -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="features-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">Under the hood</p>
		<h2 id="features-heading" class="mb-10 max-w-2xl text-2xl font-semibold tracking-tight sm:text-3xl" style="color: var(--text);">
			A plain Go wrapper underneath
		</h2>
		<div class="grid gap-x-8 gap-y-6 sm:grid-cols-2 lg:grid-cols-3">
			{#each features as f (f.title)}
				<div class="feature">
					<h3 class="mb-1 text-[0.95rem] font-semibold" style="color: var(--text);">{f.title}</h3>
					<p class="text-sm leading-relaxed" style="color: var(--text-2);">{f.description}</p>
				</div>
			{/each}
		</div>
		<p class="mt-10 text-sm" style="color: var(--text-2);">
			Low-level control? Use the <a href="{base}/docs/usage-client" class="inline-link">client</a> directly, or the
			<a href="{base}/docs/usage-manager" class="inline-link">manager</a> for lifecycle and reconnects.
		</p>
	</div>
</section>

<!-- Ecosystem -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="ecosystem-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">Ecosystem</p>
		<h2 id="ecosystem-heading" class="mb-3 text-2xl font-semibold tracking-tight sm:text-3xl" style="color: var(--text);">Built on the same SDK</h2>
		<p class="mb-10 max-w-2xl text-sm leading-relaxed sm:text-base" style="color: var(--text-2);">
			More tools built on the same SDK, for AI-assisted development and terminal workflows.
		</p>
		<div class="grid gap-4 lg:grid-cols-2 [&>*]:min-w-0">
			<div class="card flex flex-col p-6">
				<div class="mb-3 flex flex-wrap items-center gap-3">
					<span class="icon">
						<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 17l6-6-6-6M12 19h8" /></svg>
					</span>
					<h3 class="text-base font-semibold" style="color: var(--text);">SimConnect MCP</h3>
					<span class="pill pill-brand">MCP server</span>
				</div>
				<p class="text-sm leading-relaxed" style="color: var(--text-2);">
					Let AI assistants query live simulator data and the full SimConnect SDK reference through the Model Context Protocol. Works with Claude Code, Claude Desktop, and any MCP-compatible client.
				</p>
				<div class="mt-5 flex flex-wrap gap-2">
					{#each ['1 800+ SimVars', 'Live data', 'Events', 'AI traffic', 'MSFS 2020 & 2024', '78 MCP tools'] as tag (tag)}
						<span class="pill">{tag}</span>
					{/each}
				</div>
				<div class="mt-auto flex flex-wrap gap-3 pt-6">
					<a href="https://simconnect-mcp.mrlm.net/" target="_blank" rel="noopener noreferrer" class="btn">View project {@render external()}</a>
					<a href="https://github.com/mrlm-net/simconnect-mcp" target="_blank" rel="noopener noreferrer" class="btn">GitHub</a>
				</div>
			</div>

			<div class="card flex flex-col p-6">
				<div class="mb-3 flex flex-wrap items-center gap-3">
					<span class="icon">
						<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M7 9l3 3-3 3M13 15h4" /></svg>
					</span>
					<h3 class="text-base font-semibold" style="color: var(--text);">simvar-cli</h3>
					<span class="pill pill-brand">CLI tool</span>
				</div>
				<p class="text-sm leading-relaxed" style="color: var(--text-2);">
					Read, write, and stream MSFS simulation variables straight from the terminal. REPL, watch mode with CSV/JSON output, and a config file, with nothing to install beyond the Go toolchain.
				</p>
				<div class="term mt-5">
					<div class="term-head">$ simvar-cli</div>
					<div class="term-body">
						<div><span style="color: var(--text-3);">›</span> get <span class="str">"PLANE ALTITUDE"</span> feet float64</div>
						<div><span style="color: var(--text-3);">›</span> watch <span class="str">"AIRSPEED INDICATED"</span> knots float64</div>
						<div><span style="color: var(--text-3);">›</span> set <span class="str">"AUTOPILOT HEADING LOCK DIR"</span> degrees 270</div>
					</div>
				</div>
				<div class="mt-auto flex flex-wrap gap-3 pt-6">
					<a href="{base}/docs/simvar-cli" class="btn">Documentation {@render arrow()}</a>
					<a href="{siteConfig.repoUrl}/tree/main/cmd/simvar-cli" target="_blank" rel="noopener noreferrer" class="btn">GitHub</a>
				</div>
			</div>
		</div>
	</div>
</section>

<!-- Docs -->
<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="quick-links-heading">
	<div class="mx-auto max-w-6xl">
		<p class="eyebrow mb-3">Explore the docs</p>
		<h2 id="quick-links-heading" class="mb-10 text-2xl font-semibold tracking-tight sm:text-3xl" style="color: var(--text);">Where to start</h2>
		<div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
			{#each quickLinks as d (d.href)}
				<a href={d.href} class="card group block p-5">
					<div class="mb-2 flex items-center justify-between text-sm font-semibold" style="color: var(--text);">
						{d.title}
						<span class="go" style="color: var(--text-3);">{@render arrow()}</span>
					</div>
					<p class="text-sm leading-relaxed" style="color: var(--text-2);">{d.description}</p>
				</a>
			{/each}
		</div>
	</div>
</section>

<!-- Maker, commercial use, sponsor -->
<section class="px-6 pb-20">
	<div class="mx-auto grid max-w-6xl gap-4 lg:grid-cols-3">
		<div class="maker card p-8">
			<p class="eyebrow mb-3">Made in Prague</p>
			<h2 class="mb-3 text-xl font-semibold tracking-tight" style="color: var(--text);">Made by {siteConfig.maker.name}</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				A Prague development studio built around flight simulation, based near LKPR. Its simulators and apps stand on this SDK.
			</p>
			<a href={siteConfig.maker.url} target="_blank" rel="noopener noreferrer" class="btn btn-primary">Visit {siteConfig.maker.name} {@render external()}</a>
		</div>
		<div class="card p-8">
			<p class="eyebrow mb-3">Business Source License 1.1</p>
			<h2 class="mb-3 text-xl font-semibold tracking-tight" style="color: var(--text);">Commercial use</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				Free for personal, hobby, community, education and non-profit use. A paid add-on or product, a paid service, or use inside a business needs a commercial licence: open an issue and we'll sort it out.
			</p>
			<a href="{siteConfig.repoUrl}/issues" target="_blank" rel="noopener noreferrer" class="btn">Open an issue {@render external()}</a>
		</div>
		<div class="card p-8">
			<p class="eyebrow mb-3">Back open-source MSFS tooling</p>
			<h2 class="mb-3 flex items-center gap-2 text-xl font-semibold tracking-tight" style="color: var(--text);">
				<svg width="18" height="18" viewBox="0 0 24 24" fill="var(--danger)" aria-hidden="true"><path d="M20.84 4.61a5.5 5.5 0 0 0-7.78 0L12 5.67l-1.06-1.06a5.5 5.5 0 0 0-7.78 7.78l1.06 1.06L12 21.23l7.78-7.78 1.06-1.06a5.5 5.5 0 0 0 0-7.78z" /></svg>
				Support the project
			</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				Sponsoring covers infrastructure costs, development time, and MSFS&nbsp;2020&nbsp;&amp;&nbsp;2024 licences required to test against real simulator versions.
			</p>
			<a href="https://revolut.me/mrlm?currency=EUR" target="_blank" rel="noopener noreferrer" class="btn">Sponsor via Revolut {@render external()}</a>
		</div>
	</div>
	<p class="mx-auto mt-10 max-w-6xl text-center text-sm" style="color: var(--text-3);">
		Microsoft Flight Simulator&nbsp;2020&nbsp;&amp;&nbsp;2024 &middot; Go&nbsp;1.27+ &middot; Windows &middot; Zero external dependencies
	</p>
</section>

<style>
	/* --- Hero: always dark, whatever the theme ------------------------------ */
	.hero {
		color: #e8eef5;
		background:
			radial-gradient(ellipse 60% 70% at 78% 35%, rgba(94, 224, 193, 0.12) 0%, transparent 65%),
			radial-gradient(ellipse 50% 60% at 10% 0%, rgba(74, 104, 132, 0.35) 0%, transparent 70%),
			#070b10;
	}
	.grid-bg {
		position: absolute;
		inset: 0;
		background-image:
			linear-gradient(rgba(120, 160, 190, 0.07) 1px, transparent 1px),
			linear-gradient(90deg, rgba(120, 160, 190, 0.07) 1px, transparent 1px);
		background-size: 44px 44px;
		mask-image: radial-gradient(ellipse 80% 70% at 50% 40%, #000 40%, transparent 100%);
	}
	.hero h1 {
		color: #f2f6fa;
	}
	.glow-word {
		background: linear-gradient(100deg, #5ee0c1 0%, #9db6cc 60%, #e8eef5 100%);
		-webkit-background-clip: text;
		background-clip: text;
		color: transparent;
		text-shadow: 0 0 40px rgba(94, 224, 193, 0.25);
	}
	.hpill {
		display: inline-flex;
		align-items: center;
		gap: 0.45rem;
		padding: 0.25rem 0.7rem;
		border: 1px solid #243444;
		border-radius: 999px;
		background: rgba(18, 26, 34, 0.7);
		color: #b7c3d1;
		font-size: 0.78rem;
	}
	a.hpill:hover {
		border-color: #3d5568;
		color: #e8eef5;
	}
	.live {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: #5ee0c1;
		box-shadow: 0 0 0 0 rgba(94, 224, 193, 0.6);
		animation: pulse 2s infinite;
	}
	@keyframes pulse {
		0% {
			box-shadow: 0 0 0 0 rgba(94, 224, 193, 0.55);
		}
		70% {
			box-shadow: 0 0 0 8px rgba(94, 224, 193, 0);
		}
		100% {
			box-shadow: 0 0 0 0 rgba(94, 224, 193, 0);
		}
	}
	.hbtn {
		display: inline-flex;
		align-items: center;
		gap: 0.5rem;
		min-height: 42px;
		padding: 0.5rem 1.15rem;
		border-radius: 6px;
		border: 1px solid #2a3b4b;
		background: rgba(18, 26, 34, 0.8);
		color: #e8eef5;
		font-size: 0.9rem;
		font-weight: 500;
		transition:
			background-color 120ms,
			border-color 120ms,
			transform 120ms;
	}
	.hbtn:hover {
		border-color: #46627a;
		background: #142029;
	}
	.hbtn-primary {
		border-color: #5ee0c1;
		background: #5ee0c1;
		color: #06221b;
		box-shadow: 0 0 24px rgba(94, 224, 193, 0.35);
	}
	.hbtn-primary:hover {
		background: #7ff0d3;
		border-color: #7ff0d3;
		transform: translateY(-1px);
	}

	/* --- The scope ------------------------------------------------------------ */
	.scope {
		display: block;
		width: 100%;
		height: auto;
		filter: drop-shadow(0 0 30px rgba(94, 224, 193, 0.15));
	}
	.sweep {
		transform-box: view-box;
		transform-origin: 200px 200px;
		animation: sweep 5s linear infinite;
	}
	@keyframes sweep {
		to {
			transform: rotate(-360deg);
		}
	}
	.rwy-label {
		font-family: var(--font-mono);
	}
	.blip {
		font-family: var(--font-mono);
		font-size: 8.5px;
	}
	.blip text {
		fill: #cfe9e0;
	}
	.blip text.sub {
		fill: #6f9a8e;
		font-size: 7px;
	}
	.blip rect,
	.blip circle {
		fill: #5ee0c1;
	}
	.blip.dep rect {
		fill: #9db6cc;
	}
	.blip.vfr circle {
		fill: #f0c36d;
	}
	.blip.vfr text {
		fill: #f3dcaa;
	}
	.blip.ovf rect {
		fill: #7b8fa1;
	}
	.blip.ovf text {
		fill: #8fa3b5;
	}
	.scope-tag {
		position: absolute;
		right: 4%;
		bottom: calc(2.5rem + 2%);
		padding: 0.2rem 0.5rem;
		border: 1px solid #1f3b4b;
		border-radius: 4px;
		background: rgba(6, 11, 16, 0.85);
		color: #6f9a8e;
		font-size: 0.68rem;
		letter-spacing: 0.06em;
	}
	@media (min-width: 1024px) {
		.scope-tag {
			bottom: calc(4rem + 2%);
		}
	}

	/* --- The frequency ticker ---------------------------------------------------- */
	.ticker {
		overflow: hidden;
		border-top: 1px solid #16232e;
		background: rgba(6, 10, 14, 0.9);
		mask-image: linear-gradient(90deg, transparent, #000 8%, #000 92%, transparent);
	}
	.ticker-track {
		display: flex;
		width: max-content;
		animation: ticker 60s linear infinite;
	}
	.ticker:hover .ticker-track {
		animation-play-state: paused;
	}
	@keyframes ticker {
		to {
			transform: translateX(-50%);
		}
	}
	.ticker-list {
		display: flex;
		gap: 2.5rem;
		padding: 0.85rem 1.25rem;
		margin: 0;
		list-style: none;
		white-space: nowrap;
		font-family: var(--font-mono);
		font-size: 0.78rem;
		color: #9fb3c2;
	}
	.ticker-list .who {
		margin-right: 0.6rem;
		padding: 0.05rem 0.35rem;
		border-radius: 3px;
		background: #11262b;
		color: #5ee0c1;
		font-size: 0.68rem;
		letter-spacing: 0.06em;
	}

	/* --- Cards --------------------------------------------------------------------- */
	.icon {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 38px;
		height: 38px;
		flex-shrink: 0;
		border-radius: 9px;
		background: var(--brand-soft);
		color: var(--brand);
	}
	.game {
		position: relative;
		transition:
			transform 160ms,
			box-shadow 160ms,
			border-color 160ms;
	}
	.game:hover {
		transform: translateY(-3px);
		border-color: var(--brand);
		box-shadow: var(--shadow-2);
	}
	.group:hover .go {
		color: var(--text) !important;
	}
	.shot {
		transition:
			transform 200ms,
			box-shadow 200ms;
	}
	.shot:hover {
		transform: translateY(-2px);
		box-shadow: var(--shadow-2);
	}
	.feature {
		padding-left: 0.9rem;
		border-left: 2px solid var(--brand);
	}
	.inline-link {
		color: var(--text);
		text-decoration: underline;
		text-decoration-color: var(--brand);
		text-underline-offset: 3px;
	}
	.maker {
		border-color: var(--brand);
		background:
			radial-gradient(ellipse 80% 80% at 100% 0%, var(--brand-soft) 0%, transparent 70%),
			var(--surface);
	}

	/* --- The rig panel ---------------------------------------------------------------- */
	.panel {
		background:
			radial-gradient(ellipse 70% 60% at 50% 30%, rgba(94, 224, 193, 0.08), transparent 70%),
			#0b1015;
		border-left: 1px solid var(--border);
	}
	.panel-label {
		color: #5d7385;
		font-size: 0.68rem;
		letter-spacing: 0.12em;
	}
	.annun {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 0.45rem;
		padding: 0.7rem 0.3rem;
		border: 1px solid #1f2b36;
		border-radius: 6px;
		background: #10171e;
		color: #7d8fa0;
		font-size: 0.6rem;
		letter-spacing: 0.06em;
		text-align: center;
		animation: annun 6s infinite;
	}
	.annun .lamp {
		width: 10px;
		height: 10px;
		border-radius: 50%;
		background: #2a3540;
		animation: lamp 6s infinite;
		animation-delay: inherit;
	}
	@keyframes lamp {
		0%,
		15% {
			background: #2a3540;
			box-shadow: none;
		}
		20%,
		90% {
			background: #5ee0c1;
			box-shadow: 0 0 10px rgba(94, 224, 193, 0.8);
		}
		100% {
			background: #2a3540;
			box-shadow: none;
		}
	}
	@keyframes annun {
		0%,
		15% {
			color: #7d8fa0;
		}
		20%,
		90% {
			color: #d6f5ec;
		}
		100% {
			color: #7d8fa0;
		}
	}
	.pfd {
		position: relative;
		height: 150px;
		overflow: hidden;
		border: 1px solid #1f2b36;
		border-radius: 8px;
		background: linear-gradient(#2f6fa8 0%, #5d97c8 49.5%, #fff 49.5%, #fff 50.5%, #8a5a2b 50.5%, #6b4320 100%);
	}
	.horizon {
		position: absolute;
		inset: -40%;
		background: linear-gradient(#2f6fa8 0%, #5d97c8 49.6%, #f5f5f5 49.6%, #f5f5f5 50.4%, #8a5a2b 50.4%, #6b4320 100%);
		animation: bank 9s ease-in-out infinite;
	}
	@keyframes bank {
		0%,
		100% {
			transform: rotate(0deg) translateY(0);
		}
		30% {
			transform: rotate(-12deg) translateY(4px);
		}
		60% {
			transform: rotate(8deg) translateY(-3px);
		}
	}
	.pfd-mark {
		position: absolute;
		top: 50%;
		left: 50%;
		width: 90px;
		height: 4px;
		margin: -2px 0 0 -45px;
		background: #f0c36d;
		box-shadow:
			0 0 0 1px #000,
			0 0 8px rgba(240, 195, 109, 0.6);
	}
	.pfd-tape {
		position: absolute;
		top: 50%;
		transform: translateY(-50%);
		padding: 0.25rem 0.45rem;
		border: 1px solid rgba(255, 255, 255, 0.5);
		background: rgba(0, 0, 0, 0.55);
		color: #f2f6fa;
		font-size: 0.75rem;
		line-height: 1.15;
		text-align: center;
	}
	.pfd-tape span {
		color: #9fb3c2;
		font-size: 0.55rem;
	}
	.pfd-tape.left {
		left: 8px;
	}
	.pfd-tape.right {
		right: 8px;
	}

	/* --- Commands and code --------------------------------------------------------------- */
	.cmd {
		display: flex;
		align-items: center;
		gap: 0.5rem;
		padding: 0.6rem 0.6rem 0.6rem 1rem;
		border: 1px solid var(--border);
		border-radius: 8px;
		background: var(--surface);
		box-shadow: var(--shadow-1);
	}
	.cmd .prompt {
		color: var(--text-3);
	}
	.cmd code {
		flex: 1;
		min-width: 0;
		overflow-x: auto;
		white-space: nowrap;
		font-family: var(--font-mono);
		font-size: 0.8125rem;
		color: var(--text);
		scrollbar-width: none;
	}
	.cmd code::-webkit-scrollbar {
		display: none;
	}
	.cmd button {
		display: inline-flex;
		padding: 0.4rem;
		border-radius: 6px;
		color: var(--text-3);
		cursor: pointer;
	}
	.cmd button:hover {
		color: var(--text);
		background: var(--surface-2);
	}
	.cmd button.ok {
		color: var(--ok);
	}
	.cmd-dark {
		border-color: #243444;
		background: rgba(10, 16, 22, 0.85);
		box-shadow: none;
	}
	.cmd-dark code {
		color: #e8eef5;
	}
	.cmd-dark .prompt {
		color: #5ee0c1;
	}
	.cmd-dark button {
		color: #7d8fa0;
	}
	.cmd-dark button:hover {
		color: #e8eef5;
		background: #142029;
	}
	.code {
		margin: 0;
		overflow-x: auto;
		padding: 1rem 1.15rem;
		background: var(--code-bg);
		font-family: var(--font-mono);
		font-size: 0.78rem;
		line-height: 1.7;
		color: var(--text);
	}
	.code-link {
		border-top: 1px solid var(--border);
		color: var(--text-2);
	}
	.code-link:hover {
		color: var(--text);
		background: var(--surface-2);
	}
	.term {
		overflow: hidden;
		border: 1px solid var(--border);
		border-radius: 8px;
		background: var(--code-bg);
		font-family: var(--font-mono);
		font-size: 0.75rem;
	}
	.term-head {
		padding: 0.4rem 0.75rem;
		border-bottom: 1px solid var(--border);
		background: var(--surface-2);
		color: var(--text-3);
	}
	.term-body {
		padding: 0.6rem 0.75rem;
		color: var(--text-2);
		overflow-x: auto;
		white-space: nowrap;
	}
	.term-body .str {
		color: var(--tok-string);
	}
</style>
