// The DreamBuiltSim Hangar Journal, read from its RSS feed while the site
// prerenders. Only links and images on dreambuiltsim.com are kept.

export const JOURNAL_URL = 'https://dreambuiltsim.com/journal/';
export const JOURNAL_FEED = 'https://dreambuiltsim.com/journal/rss.xml';

export interface JournalArticle {
	title: string;
	link: string;
	date: string; // ISO
	description: string;
	image: string | null;
}

const ORIGIN = 'https://dreambuiltsim.com/';

const decode = (s: string) =>
	s
		.replace(/^<!\[CDATA\[([\s\S]*)\]\]>$/, '$1')
		.replace(/&lt;/g, '<')
		.replace(/&gt;/g, '>')
		.replace(/&quot;/g, '"')
		.replace(/&#39;|&apos;/g, "'")
		.replace(/&#(\d+);/g, (_, n) => String.fromCodePoint(Number(n)))
		.replace(/&amp;/g, '&')
		.trim();

const tag = (item: string, name: string) => {
	const m = item.match(new RegExp(`<${name}>([\\s\\S]*?)</${name}>`));
	return m ? decode(m[1]) : '';
};

/** parseJournal reads the feed's items, newest first, dropping any it cannot use. */
export function parseJournal(xml: string, max = 4): JournalArticle[] {
	const out: JournalArticle[] = [];
	for (const [, item] of xml.matchAll(/<item>([\s\S]*?)<\/item>/g)) {
		const title = tag(item, 'title');
		const link = tag(item, 'link');
		const when = new Date(tag(item, 'pubDate'));
		if (!title || !link.startsWith(ORIGIN) || Number.isNaN(when.getTime())) continue;
		const img = item.match(/<media:content[^>]*\burl="([^"]+)"/)?.[1] ?? null;
		out.push({
			title,
			link,
			date: when.toISOString(),
			description: tag(item, 'description'),
			image: img && img.startsWith(ORIGIN) ? decode(img) : null
		});
	}
	return out.sort((a, b) => b.date.localeCompare(a.date)).slice(0, max);
}
