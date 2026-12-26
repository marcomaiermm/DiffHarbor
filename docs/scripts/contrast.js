// Run in the browser on a page, in both colour schemes: every text whose
// contrast with what is behind it is below 4.5 to 1. An empty list is good.
// Starlight sets data-theme only when a page loads, so the colours have to fit with either value.
(() => {
	const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
	const rgba = (color) => {
		canvas.clearRect(0, 0, 1, 1);
		canvas.fillStyle = color;
		canvas.fillRect(0, 0, 1, 1);
		const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data;
		return [r, g, b, a / 255];
	};
	const over = (top, below) => [0, 1, 2].map((i) => top[i] * top[3] + below[i] * (1 - top[3]));
	const light = (c) => {
		const [r, g, b] = c.map((v) => ((v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
		return 0.2126 * r + 0.7152 * g + 0.0722 * b;
	};
	const behind = (el) => {
		const layers = [];
		for (let e = el; e; e = e.parentElement) layers.push(rgba(getComputedStyle(e).backgroundColor));
		return layers.reverse().reduce((below, layer) => over(layer, below), [255, 255, 255]);
	};
	const low = new Map();
	let checked = 0;
	const { dataset } = document.documentElement;
	const { theme } = dataset;
	const texts = [...document.querySelectorAll('body *')];
	for (const [set, el] of ['light', 'dark'].flatMap((set) => texts.map((el) => [set, el]))) {
		if (dataset.theme !== set) dataset.theme = set;
		if (![...el.childNodes].some((n) => n.nodeType === 3 && n.data.trim()) || !el.checkVisibility()) continue;
		const back = behind(el);
		const text = over(rgba(getComputedStyle(el).color), back);
		const [a, b] = [light(text), light(back)].sort((x, y) => y - x);
		const ratio = (a + 0.05) / (b + 0.05);
		checked++;
		if (ratio < 4.5) low.set(`${el.tagName}.${el.className}`, `${ratio.toFixed(2)} ${el.textContent.trim().slice(0, 30)}`);
	}
	dataset.theme = theme;
	return JSON.stringify({ dark: matchMedia('(prefers-color-scheme: dark)').matches, checked, low: [...low] });
})();
