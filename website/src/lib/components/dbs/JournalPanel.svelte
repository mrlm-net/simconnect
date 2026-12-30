<script lang="ts">
	import './dbs.css';
	import type { JournalArticle } from '$lib/dbs/journal.js';

	let { articles, url }: { articles: JournalArticle[]; url: string } = $props();

	const latest = $derived(articles[0]);
	const day = (iso: string) =>
		new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' });
</script>

<section class="px-6 pt-10" aria-labelledby="journal-heading">
	<div class="dbs journal mx-auto max-w-6xl">
		<div class="min-w-0 flex-1">
			<h2 id="journal-heading" class="dbs-label mb-2">DreamBuiltSim · Hangar Journal{#if latest}&nbsp;· {day(latest.date)}{/if}</h2>
			{#if latest}
				<a href={latest.link} target="_blank" rel="noopener noreferrer" class="dbs-title title">{latest.title}</a>
				<p class="desc">{latest.description}</p>
			{:else}
				<p class="desc">Notes from the studio that builds on this SDK: the rig, the patches it waits out, the tools behind the cockpit.</p>
			{/if}
		</div>
		<a href={url} target="_blank" rel="noopener noreferrer" class="dbs-btn more">Journal <span aria-hidden="true">↗</span></a>
	</div>
</section>

<style>
	.journal {
		display: flex;
		align-items: center;
		gap: 1.5rem;
		padding: 1.1rem 1.5rem;
		background: #070707;
		color: #a8a8ae;
		border: 1px solid rgb(255 255 255 / 0.08);
	}
	.title {
		display: block;
		font-size: 1.35rem;
		color: #fff;
	}
	/* Light theme: DreamBuiltSim's cream and ink, like the rig card */
	:global(:root[data-theme='light']) .journal {
		background: var(--dbs-cream);
		color: var(--dbs-fg);
		border-color: var(--dbs-rule);
	}
	:global(:root[data-theme='light']) .title,
	:global(:root[data-theme='light']) .more {
		color: var(--dbs-ink);
	}
	:global(:root[data-theme='light']) .more:hover {
		background: var(--dbs-ink);
		color: #fff;
	}
	@media (prefers-color-scheme: light) {
		:global(:root:not([data-theme='dark'])) .journal {
			background: var(--dbs-cream);
			color: var(--dbs-fg);
			border-color: var(--dbs-rule);
		}
		:global(:root:not([data-theme='dark'])) .title,
		:global(:root:not([data-theme='dark'])) .more {
			color: var(--dbs-ink);
		}
		:global(:root:not([data-theme='dark'])) .more:hover {
			background: var(--dbs-ink);
			color: #fff;
		}
	}
	.title:hover {
		text-decoration: underline;
		text-underline-offset: 4px;
	}
	.desc {
		margin-top: 0.3rem;
		font-size: 0.85rem;
		line-height: 1.5;
		overflow: hidden;
		display: -webkit-box;
		-webkit-line-clamp: 1;
		line-clamp: 1;
		-webkit-box-orient: vertical;
	}
	.more {
		flex: none;
		height: 40px;
		color: #f2f1ec;
	}
	.more:hover {
		background: #f2f1ec;
		color: #070707;
	}
	@media (max-width: 640px) {
		.journal {
			flex-wrap: wrap;
			padding: 1rem;
		}
		.desc {
			-webkit-line-clamp: 2;
			line-clamp: 2;
		}
	}
</style>
