import type { APIRoute } from 'astro';
import { allPages, markdown } from '../lib/pages';

export const getStaticPaths = async () =>
	(await allPages()).map((page) => ({ params: { page: page.id }, props: { body: page.markdown } }));

export const GET: APIRoute = ({ props }) => markdown(props.body);
