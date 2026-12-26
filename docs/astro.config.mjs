import { satteri } from '@astrojs/markdown-satteri';
import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';
import { codeTheme, consoleBlocks, images, links, programName } from './plugins.mjs';
import { pages as sidebar } from './sidebar.mjs';
import { base, description, site } from './site.mjs';

export default defineConfig({
	site,
	base,
	redirects: { '/': `${base}/overview/` },
	markdown: { processor: satteri({ hastPlugins: [programName, links, images] }) },
	integrations: [
		starlight({
			title: 'DiffHarbor',
			description,
			tableOfContents: false,
			pagination: false,
			credits: false,
			customCss: ['@fontsource-variable/geist', '@fontsource-variable/geist-mono', './src/styles/docs.css'],
			components: {
				Header: './src/components/Header.astro',
				Sidebar: './src/components/Sidebar.astro',
				PageTitle: './src/components/PageTitle.astro',
			},
			expressiveCode: {
				// The colours of src/styles/docs.css.
				themes: [
					codeTheme('dark', { surface: '#1a1b26', ink: '#c0caf5', soft: '#a9b1d6', muted: '#98a1cc', program: '#e0af68', key: '#7aa2f7' }),
					codeTheme('light', { surface: '#ffffff', ink: '#1f2335', soft: '#4a5170', muted: '#5d6484', program: '#835f26', key: '#1f5fc4' }),
				],
				useDarkModeMediaQuery: true,
				themeCssSelector: () => false,
				minSyntaxHighlightingColorContrast: 0,
				defaultProps: { frame: 'none' },
				plugins: [consoleBlocks()],
				styleOverrides: {
					borderRadius: '0.75rem',
					borderColor: 'var(--rule)',
					codeBackground: 'var(--surface)',
					codeFontSize: '0.8125rem',
					codeLineHeight: '1.4rem',
					codePaddingBlock: '0.5625rem',
					codePaddingInline: '0.9375rem',
					focusBorder: 'var(--accent)',
					frames: { frameBoxShadowCssValue: 'none' },
				},
			},
			sidebar,
			routeMiddleware: './src/routeData.ts',
		}),
	],
});
