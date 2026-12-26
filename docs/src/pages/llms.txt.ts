import type { APIRoute } from 'astro';
import { description } from '../../site.mjs';
import { allPages, markdown, root } from '../lib/pages';

export const GET: APIRoute = async () => {
	const lines = [
		'# DiffHarbor',
		'',
		`> ${description}`,
		'> Every page is Markdown at its address with .md in place of the last slash.',
		'',
		`All pages in one file: ${root}/llms-full.txt`,
		'',
	];
	let group: string | undefined;
	for (const page of await allPages()) {
		if (page.group !== group) lines.push('', `## ${page.group}`, '');
		group = page.group;
		lines.push(`- [${page.title}](${page.url}): ${page.description}`);
	}
	return markdown(lines.join('\n') + '\n', 'text/plain');
};
