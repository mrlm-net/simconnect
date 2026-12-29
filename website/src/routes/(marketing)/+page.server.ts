import type { PageServerLoad } from './$types.js';
import { JOURNAL_FEED, parseJournal, type JournalArticle } from '$lib/dbs/journal.js';

interface GitHubRelease {
	tag_name: string;
}

interface GitHubMilestone {
	number: number;
	title: string;
	due_on: string | null;
	open_issues: number;
	closed_issues: number;
}

// Set in CI: unauthenticated API calls from shared runners hit the rate limit,
// and the hero then loses its release and milestone pills.
const token = process.env.GITHUB_TOKEN;
const headers: Record<string, string> = {
	Accept: 'application/vnd.github+json',
	...(token ? { Authorization: `Bearer ${token}` } : {})
};

export const load: PageServerLoad = async ({ fetch }) => {
	let release: string | null = null;
	let milestone: { number: number; title: string; progress: number } | null = null;

	try {
		const res = await fetch(
			'https://api.github.com/repos/mrlm-net/simconnect/releases/latest',
			{ headers }
		);
		if (res.ok) {
			const data: GitHubRelease = await res.json();
			release = data.tag_name;
		}
	} catch {
		// Build continues without release data
	}

	try {
		const res = await fetch(
			'https://api.github.com/repos/mrlm-net/simconnect/milestones?state=open&sort=due_on&direction=asc',
			{ headers }
		);
		if (res.ok) {
			const milestones: GitHubMilestone[] = await res.json();
			const candidates = milestones
				.filter((m) => m.due_on !== null && m.open_issues + m.closed_issues > 0)
				.sort((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }));
			if (candidates.length > 0) {
				const m = candidates[0];
				const total = m.open_issues + m.closed_issues;
				milestone = {
					number: m.number,
					title: m.title,
					progress: Math.round((m.closed_issues / total) * 100)
				};
			}
		}
	} catch {
		// Build continues without milestone data
	}

	// The DreamBuiltSim journal panel: without the feed it shows no articles.
	let journal: JournalArticle[] = [];
	try {
		const res = await fetch(JOURNAL_FEED, { headers: { Accept: 'application/rss+xml' } });
		if (res.ok) journal = parseJournal(await res.text());
	} catch {
		// Build continues without the journal's articles
	}

	return { release, milestone, journal };
};
