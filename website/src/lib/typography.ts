// Curly quotes and apostrophes for text that comes from frontmatter or data and so
// skips the markdown pipeline's smartypants. Leave code and meta tags straight.
export function smart(s: string): string {
	return s
		.replace(/(\w)'(\w)/g, '$1’$2')
		.replace(/(^|[\s(])'/g, '$1‘')
		.replace(/'/g, '’')
		.replace(/(^|[\s(])"/g, '$1“')
		.replace(/"/g, '”');
}
