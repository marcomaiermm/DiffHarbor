import { InlineStyleAnnotation } from 'astro-expressive-code';
import { base } from './site.mjs';
import { consoleCommands } from './src/lib/console.mjs';

const sizes = Object.fromEntries(['report', 'guide'].map((name) => [`/pictures/${name}.webp`, { width: 1120, height: 700 }]));

/** `console` blocks: the program is coloured, and copying gives the commands without prompt and output. */
export function consoleBlocks() {
	const walk = (node, visit) => {
		visit(node);
		node.children?.forEach((child) => walk(child, visit));
	};
	return {
		name: 'console-blocks',
		hooks: {
			// The grammar leaves the command after the prompt plain.
			annotateCode: ({ codeBlock, styleVariants }) => {
				if (codeBlock.language !== 'console') return;
				for (const line of codeBlock.getLines()) {
					const program = line.text.match(/^\$ (\S+)/)?.[1];
					if (!program) continue;
					styleVariants.forEach(({ theme }, styleVariantIndex) =>
						line.addAnnotation(
							new InlineStyleAnnotation({
								styleVariantIndex,
								inlineRange: { columnStart: 2, columnEnd: 2 + program.length },
								color: theme.colors['terminal.ansiCyan'],
							})
						)
					);
				}
			},
			postprocessRenderedBlock: ({ codeBlock, renderData }) => {
				if (codeBlock.language !== 'console') return;
				// The copy script reads U+007F as a line break.
				const copied = consoleCommands(codeBlock.code).join('\n').replaceAll('\n', '\x7F');
				walk(renderData.blockAst, (node) => {
					if (node.properties?.dataCode !== undefined) node.properties.dataCode = copied;
					if (node.properties?.['data-code'] !== undefined) node.properties['data-code'] = copied;
				});
			},
		},
	};
}

/** Marks the program's name in inline code, as code blocks do. */
export const programName = {
	name: 'program-name',
	element: [
		{
			filter: ['code'],
			visit(node, ctx) {
				if (ctx.parent(node)?.tagName === 'pre') return;
				const [name, rest] = ctx.textContent(node).split(/(?<=^diffharbor)(?= |$)/);
				if (name !== 'diffharbor') return;
				return {
					type: 'element',
					tagName: 'code',
					properties: { ...node.properties },
					children: [
						{
							type: 'element',
							tagName: 'span',
							properties: { className: ['program'] },
							children: [{ type: 'text', value: name }],
						},
						...(rest ? [{ type: 'text', value: rest }] : []),
					],
				};
			},
		},
	],
};

const inBase = (/** @type {string} */ path) => (/^\/(?!\/)/.test(path) && !path.startsWith(`${base}/`) ? base + path : path);

/** Pages link to each other as `/host/server/`; the site is served below `base`. */
export const links = {
	name: 'links',
	element: [
		{
			filter: ['a'],
			visit(node) {
				const { href } = node.properties;
				if (!href || inBase(href) === href) return;
				return { ...node, properties: { ...node.properties, href: inBase(href) } };
			},
		},
	],
};

/** A picture, `![…](/pictures/x.webp)`, with its size, so the page doesn't jump. */
export const images = {
	name: 'images',
	element: [
		{
			filter: ['img'],
			visit(node) {
				const { src } = node.properties;
				if (!src || inBase(src) === src) return;
				return { ...node, properties: { ...node.properties, src: inBase(src), ...sizes[src] } };
			},
		},
	],
};

/** Amber marks the program and blue the keys of settings; everything else is ink, soft or muted. */
export const codeTheme = (type, c) => ({
	name: `diffharbor-${type}`,
	type,
	colors: { 'editor.background': c.surface, 'editor.foreground': c.ink, 'terminal.ansiCyan': c.program },
	settings: [
		{ settings: { foreground: c.ink } },
		{
			scope: ['comment', 'punctuation.definition.comment', 'punctuation.separator.prompt'],
			settings: { foreground: c.muted },
		},
		{ scope: ['meta.output.shell-session'], settings: { foreground: c.soft } },
		{
			scope: ['entity.name.function.shell', 'entity.name.command.shell', 'support.function.builtin.shell'],
			settings: { foreground: c.program },
		},
		{
			scope: ['support.type.property-name.json', 'entity.name.tag.yaml', 'keyword.other.definition.ini', 'variable.other.assignment.shell'],
			settings: { foreground: c.key },
		},
	],
});
