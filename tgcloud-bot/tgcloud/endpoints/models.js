import { EndpointError } from 'sdk';
import { callBridge, isUserWhitelisted } from '../lib/bridge.js';

export default async function (_params, ctx) {
  if (!(await isUserWhitelisted(ctx?.user?.id))) {
    throw new EndpointError('Access denied: user not whitelisted');
  }
  return await callBridge('/v1/models');
}
