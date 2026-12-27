import type { SiteConfig } from '$lib/types/index.js';

export const siteConfig: SiteConfig = {
	title: 'SimConnect Go SDK',
	description:
		'Go SDK for MSFS 2020/2024: build sim games, ATC games, living airports and cockpit rigs on SimConnect.dll',
	repoUrl: 'https://github.com/mrlm-net/simconnect',
	basePath: '',
	url: 'https://simconnect.mrlm.net',
	ogImage: '/hero.png',
	ogImageWidth: 1057,
	ogImageHeight: 639,
	locale: 'en_US',
	license: 'BUSL-1.1',
	licenseLabel: 'BSL 1.1 · non-commercial',
	since: 2025,
	glyph: 'sc',
	maker: { name: 'DreamBuiltSim', url: 'https://dreambuiltsim.com' },
	nav: [
		{ title: 'Docs', href: '/docs' },
		{ title: 'Games', href: '/docs/games', match: '/docs/game' },
		{ title: 'Showcase', href: '/docs/showcase' },
		{ title: 'Examples', href: '/docs/examples' },
		{ title: 'Changelog', href: '/changelog' }
	]
};
