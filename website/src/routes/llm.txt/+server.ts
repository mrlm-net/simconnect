import type { RequestHandler } from './$types.js';
import { loadDocIndex } from '$lib/content/pipeline.server.js';
import { siteConfig } from '$lib/config/site.js';
import { sectionMeta, orderedSections } from '$lib/config/navigation.js';

export const prerender = true;

export const GET: RequestHandler = () => {
	const baseUrl = `${siteConfig.url}${siteConfig.basePath}`;
	const docs = loadDocIndex();
	docs.sort((a, b) => a.order - b.order);

	// One list per docs section, in the navigation's order.
	const docList = orderedSections(new Set(docs.map((d) => d.section)))
		.map((id) => {
			const items = docs
				.filter((d) => d.section === id)
				.map((doc) => `- [${doc.title}](${baseUrl}/docs/${doc.slug}): ${doc.description}`)
				.join('\n');
			return `### ${sectionMeta[id]?.title ?? id}\n\n${items}`;
		})
		.join('\n\n');

	const content = `# ${siteConfig.title}

> ${siteConfig.description}

## Key URLs

- Website: ${baseUrl}/
- Getting Started: ${baseUrl}/docs/getting-started
- Build Games: ${baseUrl}/docs/games
- Built with simconnect: ${baseUrl}/docs/showcase
- Documentation: ${baseUrl}/docs
- Examples: ${baseUrl}/docs/examples
- Changelog: ${baseUrl}/changelog
- Repository: ${siteConfig.repoUrl}
- Go Reference: https://pkg.go.dev/github.com/mrlm-net/simconnect

## Documentation

${docList}
`;

	return new Response(content, {
		headers: {
			'Content-Type': 'text/plain; charset=utf-8'
		}
	});
};
