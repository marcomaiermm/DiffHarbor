import { defineRouteMiddleware } from '@astrojs/starlight/route-data';
import { base } from '../site.mjs';

/** Names the Markdown version in each page's HTML. */
export const onRequest = defineRouteMiddleware(({ locals }) => {
	const { entry, head } = locals.starlightRoute;
	if (entry.id === '404') return;
	head.push({ tag: 'link', attrs: { rel: 'alternate', type: 'text/markdown', href: `${base}/${entry.id}.md` } });
});
