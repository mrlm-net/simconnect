<script lang="ts">
	import { smart } from '$lib/typography';
	import { base } from '$app/paths';
	import SeoHead from '$lib/components/seo/SeoHead.svelte';
	import { siteConfig } from '$lib/config/site.js';
	import type { DocMeta } from '$lib/types/index.js';
	import { sectionMeta, orderedSections } from '$lib/config/navigation.js';

	let { data }: { data: { docs: DocMeta[] } } = $props();

	function groupBySection(docs: DocMeta[]): [string, DocMeta[]][] {
		const groups = new Map<string, DocMeta[]>();
		for (const doc of docs) {
			const list = groups.get(doc.section) ?? [];
			list.push(doc);
			groups.set(doc.section, list);
		}
		return orderedSections(groups.keys()).map((id) => [id, groups.get(id)!.sort((a, b) => a.order - b.order)]);
	}

	const groups = $derived(groupBySection(data.docs));

	const externalLinks = [
		{
			section: 'Go Reference',
			links: [
				{
					title: 'pkg.go.dev',
					href: 'https://pkg.go.dev/github.com/mrlm-net/simconnect',
					description: 'Full API reference'
				}
			]
		},
		{
			section: 'SimConnect SDK',
			links: [
				{
					title: 'SDK Documentation',
					href: 'https://docs.flightsimulator.com/html/Programming_Tools/SimConnect/SimConnect_SDK.htm',
					description: 'Official MSFS docs'
				},
				{
					title: 'Event IDs',
					href: 'https://docs.flightsimulator.com/html/Programming_Tools/Event_IDs/Event_IDs.htm',
					description: 'Key event reference'
				},
				{
					title: 'Simulation Variables',
					href: 'https://docs.flightsimulator.com/html/Programming_Tools/SimVars/Simulation_Variables.htm',
					description: 'SimVar reference'
				}
			]
		},
		{
			section: 'Project',
			links: [
				{
					title: 'GitHub Repository',
					href: 'https://github.com/mrlm-net/simconnect',
					description: 'Source code & issues'
				},
				{
					title: 'Examples',
					href: `${base}/docs/examples`,
					description: 'The airport map and 40+ examples',
					internal: true
				},
				{
					title: 'DreamBuiltSim',
					href: siteConfig.maker.url,
					description: 'The studio that makes the SDK'
				}
			]
		}
	];
</script>

<SeoHead
	{siteConfig}
	title="Documentation – SimConnect Go SDK"
	description="SimConnect Go SDK documentation: game-building guides, the client, the manager, navigation, aircraft, traffic and tools"
	path="/docs"
/>

<div class="flex">
	<div class="min-w-0 flex-1 px-6 py-10 sm:px-10 lg:py-14">
		<h1 class="mb-2 text-3xl font-semibold tracking-tight" style="color: var(--color-text-primary);">
			Documentation
		</h1>
		<p class="mb-8" style="color: var(--color-text-secondary);">
			Guides for building games, rigs and add-ons on the SimConnect Go SDK, and the full reference.
			New here? Start with <a href="{base}/docs/getting-started" class="underline">Getting Started</a>, or
			<a href="{base}/docs/games" class="underline">Build Games</a>.
		</p>

		{#each groups as [section, docs]}
			<div class="mb-8">
				<h2
					class="eyebrow mb-3"
				>
					{sectionMeta[section]?.title ?? section}
				</h2>
				<div class="space-y-3">
					{#each docs as doc}
						<a
							href="{base}/docs/{doc.slug}"
							class="card group block p-4"
						>
							<h3 class="mb-1 font-medium" style="color: var(--text);">
								{doc.title}
							</h3>
							{#if doc.description}
								<p class="text-sm" style="color: var(--color-text-secondary);">
									{smart(doc.description)}
								</p>
							{/if}
						</a>
					{/each}
				</div>
			</div>
		{/each}
	</div>

	<aside class="toc-aside hidden shrink-0 pr-4 xl:block">
		<nav class="pt-12 pb-6 pr-6" style="min-width: 280px;" aria-label="External resources">
			{#each externalLinks as group}
				<div class="mb-5">
					<p
						class="eyebrow mb-2"
					>
						{group.section}
					</p>
					<ul class="space-y-1.5">
						{#each group.links as link}
							<li>
								<a
									href={link.href}
									target={link.internal ? undefined : '_blank'}
									rel={link.internal ? undefined : 'noopener noreferrer'}
									class="group block"
								>
									<span
										class="flex items-center gap-1 text-sm transition-colors"
										style="color: var(--text);"
									>
										{link.title}
										{#if !link.internal}
											<span class="text-xs" style="color: var(--color-text-muted);">&nearr;</span>
										{/if}
									</span>
									<span class="text-xs" style="color: var(--color-text-muted);">
										{link.description}
									</span>
								</a>
							</li>
						{/each}
					</ul>
				</div>
			{/each}
		</nav>
	</aside>
</div>
