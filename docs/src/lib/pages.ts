import { getCollection } from 'astro:content';
import { pages as order } from '../../sidebar.mjs';
import { base, site } from '../../site.mjs';
import { plain } from './markdown';

export const root = site + base;

const listed = order.flatMap((entry) =>
	(entry.items ?? [entry]).map((page) => ({ ...page, group: entry.items ? entry.label : undefined }))
);

/** Every page in the sidebar's order, with its Markdown. */
export async function allPages() {
	const docs = await getCollection('docs');
	const lost = docs.filter(({ id }) => !listed.some(({ slug }) => slug === id));
	if (lost.length) throw new Error(`Not in sidebar.mjs: ${lost.map(({ id }) => id).join(', ')}`);
	return listed.map((page) => {
		const doc = docs.find(({ id }) => id === page.slug);
		if (!doc) throw new Error(`No page for ${page.slug} in sidebar.mjs`);
		const { title, description } = doc.data;
		if (!description) throw new Error(`${doc.id} has no description`);
		return {
			id: doc.id,
			title,
			description,
			group: page.group,
			url: `${root}/${doc.id}.md`,
			markdown: `---\ntitle: ${JSON.stringify(title)}\ndescription: ${JSON.stringify(description)}\nurl: ${root}/${doc.id}/\n---\n\n${plain(doc.id, title, doc.body ?? '', root)}`,
		};
	});
}

export const markdown = (body: string, type = 'text/markdown') =>
	new Response(body, { headers: { 'Content-Type': `${type}; charset=utf-8` } });
