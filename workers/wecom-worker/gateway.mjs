// The native bot authentication stays in the SDK's WebSocket frames.
export function wecomGatewayOptions({ transport = 'direct', gatewayURL = process.env.WECOM_STREAM_GATEWAY_URL || '', gatewayKey = '' } = {}) {
  if (transport === 'direct') { if (gatewayKey) throw new Error('gateway_key_requires_gateway_transport'); return {}; }
  const normalizedURL = String(gatewayURL || '').trim();
  if (!['gateway', 'apisix'].includes(transport) || !normalizedURL.startsWith('wss://') || typeof gatewayKey !== 'string' || gatewayKey.length < 32 || /[\s\0]/u.test(gatewayKey)) throw new Error('invalid_wecom_gateway_configuration');
  return { wsUrl: normalizedURL, wsOptions: { headers: { apikey: gatewayKey }, rejectUnauthorized: true, followRedirects: false, handshakeTimeout: 20_000 } };
}
