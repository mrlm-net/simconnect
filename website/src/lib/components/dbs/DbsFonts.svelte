<script lang="ts">
	// DreamBuiltSim's type (Oswald titles, Poppins text), served from
	// static/dbs/fonts. A face downloads only when text set in it renders.
	import { base } from '$app/paths';

	const face = (family: string, weight: number, file: string) =>
		`@font-face{font-family:'${family}';font-style:normal;font-weight:${weight};font-display:swap;src:url('${base}/dbs/fonts/${file}.woff2') format('woff2');unicode-range:U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+0304,U+0308,U+0329,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD}`;

	const css = [
		face('DBS Oswald', 400, 'oswald-latin-400-normal'),
		face('DBS Oswald', 500, 'oswald-latin-500-normal'),
		face('DBS Poppins', 400, 'poppins-latin-400-normal'),
		face('DBS Poppins', 500, 'poppins-latin-500-normal')
	].join('');
</script>

<svelte:head>
	{@html `<style>${css}</style>`}
</svelte:head>
