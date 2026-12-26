/** The commands of a `console` block, without prompt and output. A line that ends with \ goes on. */
export const consoleCommands = (/** @type {string} */ code) =>
	[...code.matchAll(/^\$ ((?:.*\\\n)*.*)$/gm)].map((match) => match[1]);
