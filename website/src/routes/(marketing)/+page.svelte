<script lang="ts">
	import { base } from '$app/paths';
	import Prism from 'prismjs';
	import 'prismjs/components/prism-go';
	import SeoHead from '$lib/components/seo/SeoHead.svelte';
	import JsonLd from '$lib/components/seo/JsonLd.svelte';
	import { siteConfig } from '$lib/config/site.js';
	import RadarScope from '$lib/components/RadarScope.svelte';
	import DbsFonts from '$lib/components/dbs/DbsFonts.svelte';
	import JournalPanel from '$lib/components/dbs/JournalPanel.svelte';
	import RigShowcase from '$lib/components/dbs/RigShowcase.svelte';
	import MyCrewHero from '$lib/components/dbs/MyCrewHero.svelte';
	import { JOURNAL_URL } from '$lib/dbs/journal.js';

	let { data } = $props();

	let copied = $state('');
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

	const features = [
		{ title: 'Zero dependencies', description: 'Standard library only. Nothing to audit or update.' },
		{ title: 'Fully typed', description: 'Dedicated structs, enums and typed constants throughout.' },
		{ title: 'Auto-reconnect', description: 'The manager survives simulator restarts and reports its state.' },
		{ title: 'Ready-made datasets', description: 'Aircraft, environment, facilities and traffic definitions.' },
		{ title: 'Runs offline', description: 'Test the traffic World without the simulator, faster than real time.' },
		{ title: 'MSFS 2020 & 2024', description: 'Both simulator generations, out of the box.' }
	];

	const quickLinks = [
		{
			title: 'Build games',
			description: 'Pick the game you want to make; each guide says which packages do the simulator side.',
			points: ['ATC: staffed stations, clearances, a scored tower game', 'VFR circuits, landing challenges, touchdown metrics', 'Scoring, logbooks, replays and ghosts', 'Films, spotting and instructor-panel rigs'],
			href: `${base}/docs/games`
		},
		{
			title: 'Getting started',
			description: 'From go get to a live value out of the simulator, in one page.',
			points: ['Install, and find SimConnect.dll', 'Connect and disconnect cleanly', 'Define data and read your first SimVar', 'Let the Manager reconnect for you'],
			href: `${base}/docs/getting-started`
		},
		{
			title: 'Airport map',
			description: 'The main example: a browser map of a live airport, driving real traffic in MSFS.',
			points: ['The airport’s own layout and taxi routes', 'Departures, arrivals and overflights', 'Approach and tower, with radio', 'Run it: open the map at ?icao=LKPR'],
			href: `${base}/docs/examples`
		},
		{
			title: 'Traffic overview',
			description: 'The engine behind a living airport, in reading order.',
			points: ['The World: options, hooks, HTTP API', 'Timetables, spawns and turnarounds', 'Taxi, separation and go-arounds', 'Emergencies, radio and phraseology'],
			href: `${base}/docs/traffic-overview`
		}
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

<DbsFonts />

<!-- Hero: night ops -->
<section class="hero relative overflow-hidden px-6 pt-14 pb-0 sm:pt-20">
	<div class="grid-bg" aria-hidden="true"></div>
	<div class="relative mx-auto grid max-w-6xl items-center gap-10 lg:grid-cols-[1.05fr_1fr] [&>*]:min-w-0">
		<div class="pb-6 lg:pb-16">
			<div class="mb-6 flex flex-wrap gap-2">
				<span class="hpill"><span class="live"></span>Go SDK for <a href="https://www.flightsimulator.com/" target="_blank" rel="noopener noreferrer" class="sim-link">Microsoft Flight Simulator</a> 2020&nbsp;&amp;&nbsp;<a href="https://www.flightsimulator.com/microsoft-flight-simulator-2024/" target="_blank" rel="noopener noreferrer" class="sim-link">2024</a> · <a href="https://docs.flightsimulator.com/html/Programming_Tools/SimConnect/SimConnect_SDK.htm" target="_blank" rel="noopener noreferrer" class="sim-link">SimConnect</a></span>
			</div>
			<h1 class="mb-5 text-4xl leading-[1.05] font-semibold tracking-tight sm:text-6xl">
				Build sim games<br />that feel <span class="glow-word">alive</span>.
			</h1>
			<p class="mb-8 max-w-xl text-base leading-relaxed sm:text-lg" style="color: var(--h-muted);">
				ATC games, VFR challenges, living airports and cockpit rigs, on a
				<span style="color: var(--h-fg);">typed, zero-dependency</span> Go SDK over SimConnect.dll.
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
				<a href="{siteConfig.maker.url}" target="_blank" rel="noopener noreferrer" class="hpill">made by <strong style="color: var(--h-fg);">{siteConfig.maker.name}</strong></a>
			</div>
		</div>

		<!-- The scope: LKPR tower, generated traffic -->
		<RadarScope />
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

<!-- DreamBuiltSim: the Hangar Journal -->
<JournalPanel articles={data.journal} url={JOURNAL_URL} />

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
<RigShowcase makerUrl={siteConfig.maker.url} />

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
			The apps and games of DreamBuiltSim, the studio that makes this SDK, and the open tools for AI-assisted development and the terminal.
		</p>
		<MyCrewHero makerUrl={siteConfig.maker.url} />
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
					{#each ['1 800+ SimVars', 'Live data', 'Events', 'AI traffic', 'MSFS 2020 & 2024', '78 MCP tools'] as tag (tag)}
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
				<a href={d.href} class="card group flex flex-col p-5">
					<div class="mb-2 flex items-center justify-between text-sm font-semibold" style="color: var(--text);">
						{d.title}
						<span class="go" style="color: var(--text-3);">{@render arrow()}</span>
					</div>
					<p class="mb-4 text-sm leading-relaxed lg:min-h-[4.6rem]" style="color: var(--text-2);">{d.description}</p>
					<ul class="points">
						{#each d.points as pt (pt)}
							<li>{pt}</li>
						{/each}
					</ul>
				</a>
			{/each}
		</div>
	</div>
</section>

<!-- Maker, commercial use, sponsor -->
<section class="px-6 pb-20">
	<div class="mx-auto grid max-w-6xl gap-4 lg:grid-cols-3">
		<div class="maker card flex flex-col items-start p-8">
			<p class="eyebrow mb-3">Made in Prague</p>
			<h2 class="mb-3 text-xl font-semibold tracking-tight" style="color: var(--text);">Made by {siteConfig.maker.name}</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				A Prague development studio built around flight simulation, based near LKPR. Its simulators and apps stand on this SDK.
			</p>
			<a href={siteConfig.maker.url} target="_blank" rel="noopener noreferrer" class="mt-auto btn btn-primary">Visit {siteConfig.maker.name} {@render external()}</a>
		</div>
		<div class="card flex flex-col items-start p-8">
			<p class="eyebrow mb-3">Business Source License 1.1</p>
			<h2 class="mb-3 text-xl font-semibold tracking-tight" style="color: var(--text);">Commercial use</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				Free for personal, hobby, community, education and non-profit use. A paid add-on or product, a paid service, or use inside a business needs a commercial licence: open an issue or write to hello@dreambuiltsim.com and we’ll sort it out.
			</p>
			<div class="mt-auto flex flex-wrap gap-3">
				<a href="{siteConfig.repoUrl}/issues" target="_blank" rel="noopener noreferrer" class="btn">Open an issue {@render external()}</a>
				<a href="mailto:hello@dreambuiltsim.com?subject=SimConnect%20SDK%20commercial%20licence" class="btn">Email us</a>
			</div>
		</div>
		<div class="card flex flex-col items-start p-8">
			<p class="eyebrow mb-3">Back open-source MSFS tooling</p>
			<h2 class="mb-3 flex items-center gap-2 text-xl font-semibold tracking-tight" style="color: var(--text);">
				<svg width="18" height="18" viewBox="0 0 24 24" fill="var(--danger)" aria-hidden="true"><path d="M20.84 4.61a5.5 5.5 0 0 0-7.78 0L12 5.67l-1.06-1.06a5.5 5.5 0 0 0-7.78 7.78l1.06 1.06L12 21.23l7.78-7.78 1.06-1.06a5.5 5.5 0 0 0 0-7.78z" /></svg>
				Support the project
			</h2>
			<p class="mb-6 text-sm leading-relaxed" style="color: var(--text-2);">
				Sponsoring covers infrastructure costs, development time, and MSFS&nbsp;2020&nbsp;&amp;&nbsp;2024 licences required to test against real simulator versions.
			</p>
			<a href="https://revolut.me/mrlm?currency=EUR" target="_blank" rel="noopener noreferrer" class="mt-auto btn">Sponsor via Revolut {@render external()}</a>
		</div>
	</div>
	<p class="mx-auto mt-10 max-w-6xl text-center text-sm" style="color: var(--text-3);">
		Microsoft Flight Simulator&nbsp;2020&nbsp;&amp;&nbsp;2024 &middot; Go&nbsp;1.27+ &middot; Windows &middot; Zero external dependencies
	</p>
</section>

<style>
	/* --- Hero: night ops in dark, a lit ops room in light; the scope stays a dark screen */
	.hero {
		--h-fg: #e8eef5;
		--h-title: #f2f6fa;
		--h-muted: #b7c3d1;
		--h-grid: rgba(120, 160, 190, 0.07);
		--h-glow: linear-gradient(100deg, #5ee0c1 0%, #9db6cc 60%, #e8eef5 100%);
		--h-glow-shadow: 0 0 40px rgba(94, 224, 193, 0.25);
		--h-pill-border: #243444;
		--h-pill-border-hover: #3d5568;
		--h-pill-bg: rgba(18, 26, 34, 0.7);
		--h-btn-border: #2a3b4b;
		--h-btn-border-hover: #46627a;
		--h-btn-bg: rgba(18, 26, 34, 0.8);
		--h-btn-bg-hover: #142029;
		--h-primary: #5ee0c1;
		--h-primary-hover: #7ff0d3;
		--h-primary-shadow: 0 0 24px rgba(94, 224, 193, 0.35);
		--h-rule: #16232e;
		--h-ticker-bg: rgba(6, 10, 14, 0.9);
		--h-ticker-fg: #9fb3c2;
		--h-who-bg: #11262b;
		--h-who-fg: #5ee0c1;
		--h-cmd-border: #243444;
		--h-cmd-bg: rgba(10, 16, 22, 0.85);
		--h-cmd-btn: #7d8fa0;
		--h-prompt: #5ee0c1;
		color: var(--h-fg);
		background:
			radial-gradient(ellipse 60% 70% at 78% 35%, rgba(94, 224, 193, 0.12) 0%, transparent 65%),
			radial-gradient(ellipse 50% 60% at 10% 0%, rgba(74, 104, 132, 0.35) 0%, transparent 70%),
			#070b10;
	}
	:global(:root[data-theme='light']) .hero {
		--h-fg: #15191e;
		--h-title: #10151b;
		--h-muted: #444c57;
		--h-grid: rgba(43, 52, 64, 0.07);
		--h-glow: linear-gradient(100deg, #0d8a70 0%, #2f6f8f 70%, #3c5168 100%);
		--h-glow-shadow: none;
		--h-pill-border: #d3d8df;
		--h-pill-border-hover: #9aa5b2;
		--h-pill-bg: rgba(255, 255, 255, 0.85);
		--h-btn-border: #c4cbd4;
		--h-btn-border-hover: #8d98a6;
		--h-btn-bg: #ffffff;
		--h-btn-bg-hover: #f5f6f8;
		--h-primary: #3fd2ae;
		--h-primary-hover: #5ee0c1;
		--h-primary-shadow: 0 6px 18px rgba(13, 138, 112, 0.22);
		--h-rule: #dadee4;
		--h-ticker-bg: #ffffff;
		--h-ticker-fg: #444c57;
		--h-who-bg: #dcf2eb;
		--h-who-fg: #0b6b57;
		--h-cmd-border: #d3d8df;
		--h-cmd-bg: #ffffff;
		--h-cmd-btn: #616a76;
		--h-prompt: #0d8a70;
		background:
			radial-gradient(ellipse 55% 65% at 78% 38%, rgba(94, 224, 193, 0.16) 0%, transparent 65%),
			radial-gradient(ellipse 50% 60% at 8% 0%, rgba(91, 122, 150, 0.14) 0%, transparent 70%),
			linear-gradient(180deg, #f7f8fa 0%, #eef0f3 100%);
	}
	@media (prefers-color-scheme: light) {
		:global(:root:not([data-theme='dark'])) .hero {
			--h-fg: #15191e;
			--h-title: #10151b;
			--h-muted: #444c57;
			--h-grid: rgba(43, 52, 64, 0.07);
			--h-glow: linear-gradient(100deg, #0d8a70 0%, #2f6f8f 70%, #3c5168 100%);
			--h-glow-shadow: none;
			--h-pill-border: #d3d8df;
			--h-pill-border-hover: #9aa5b2;
			--h-pill-bg: rgba(255, 255, 255, 0.85);
			--h-btn-border: #c4cbd4;
			--h-btn-border-hover: #8d98a6;
			--h-btn-bg: #ffffff;
			--h-btn-bg-hover: #f5f6f8;
			--h-primary: #3fd2ae;
			--h-primary-hover: #5ee0c1;
			--h-primary-shadow: 0 6px 18px rgba(13, 138, 112, 0.22);
			--h-rule: #dadee4;
			--h-ticker-bg: #ffffff;
			--h-ticker-fg: #444c57;
			--h-who-bg: #dcf2eb;
			--h-who-fg: #0b6b57;
			--h-cmd-border: #d3d8df;
			--h-cmd-bg: #ffffff;
			--h-cmd-btn: #616a76;
			--h-prompt: #0d8a70;
			background:
				radial-gradient(ellipse 55% 65% at 78% 38%, rgba(94, 224, 193, 0.16) 0%, transparent 65%),
				radial-gradient(ellipse 50% 60% at 8% 0%, rgba(91, 122, 150, 0.14) 0%, transparent 70%),
				linear-gradient(180deg, #f7f8fa 0%, #eef0f3 100%);
		}
	}
	.grid-bg {
		position: absolute;
		inset: 0;
		background-image:
			linear-gradient(var(--h-grid) 1px, transparent 1px),
			linear-gradient(90deg, var(--h-grid) 1px, transparent 1px);
		background-size: 44px 44px;
		mask-image: radial-gradient(ellipse 80% 70% at 50% 40%, #000 40%, transparent 100%);
	}
	.hero h1 {
		color: var(--h-title);
	}
	.glow-word {
		background: var(--h-glow);
		-webkit-background-clip: text;
		background-clip: text;
		color: transparent;
		text-shadow: var(--h-glow-shadow);
	}
	.hpill {
		display: inline-flex;
		align-items: center;
		gap: 0.45rem;
		padding: 0.25rem 0.7rem;
		border: 1px solid var(--h-pill-border);
		border-radius: 999px;
		background: var(--h-pill-bg);
		color: var(--h-muted);
		font-size: 0.78rem;
	}
	a.hpill:hover {
		border-color: var(--h-pill-border-hover);
		color: var(--h-fg);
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
		border: 1px solid var(--h-btn-border);
		background: var(--h-btn-bg);
		color: var(--h-fg);
		font-size: 0.9rem;
		font-weight: 500;
		transition:
			background-color 120ms,
			border-color 120ms,
			transform 120ms;
	}
	.hbtn:hover {
		border-color: var(--h-btn-border-hover);
		background: var(--h-btn-bg-hover);
	}
	.hbtn-primary {
		border-color: var(--h-primary);
		background: var(--h-primary);
		color: #06221b;
		box-shadow: var(--h-primary-shadow);
	}
	.hbtn-primary:hover {
		background: var(--h-primary-hover);
		border-color: var(--h-primary-hover);
		transform: translateY(-1px);
	}

	.sim-link {
		color: inherit;
		text-decoration: underline;
		text-decoration-color: rgba(94, 224, 193, 0.45);
		text-underline-offset: 2px;
	}
	.sim-link:hover {
		color: var(--h-fg);
		text-decoration-color: #5ee0c1;
	}

	/* --- The frequency ticker ---------------------------------------------------- */
	.ticker {
		overflow: hidden;
		border-top: 1px solid var(--h-rule);
		background: var(--h-ticker-bg);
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
		color: var(--h-ticker-fg);
	}
	.ticker-list .who {
		margin-right: 0.6rem;
		padding: 0.05rem 0.35rem;
		border-radius: 3px;
		background: var(--h-who-bg);
		color: var(--h-who-fg);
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
	.points {
		padding-top: 0.85rem;
		border-top: 1px solid var(--border);
		font-size: 0.8rem;
		line-height: 1.5;
		color: var(--text-3);
	}
	.points li {
		position: relative;
		padding-left: 0.9rem;
	}
	.points li + li {
		margin-top: 0.35rem;
	}
	.points li::before {
		content: '›';
		position: absolute;
		left: 0;
		color: var(--brand);
	}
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
		border-color: var(--h-cmd-border);
		background: var(--h-cmd-bg);
		box-shadow: none;
	}
	.cmd-dark code {
		color: var(--h-fg);
	}
	.cmd-dark .prompt {
		color: var(--h-prompt);
	}
	.cmd-dark button {
		color: var(--h-cmd-btn);
	}
	.cmd-dark button:hover {
		color: var(--h-fg);
		background: var(--h-btn-bg-hover);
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
