// Access-only app-server login. The refresh token never enters this process.
export function externalAuthTokens(value, previousAccountId = '') {
  if (!value || typeof value.accessToken !== 'string' || value.accessToken.length < 20 || value.accessToken.length > 32768 || /\s/.test(value.accessToken) || typeof value.chatgptAccountId !== 'string' || !value.chatgptAccountId || value.chatgptAccountId.length > 256 || (previousAccountId && previousAccountId !== value.chatgptAccountId)) throw new Error('openai_external_auth_unavailable');
  return { accessToken: value.accessToken, chatgptAccountId: value.chatgptAccountId, ...(typeof value.chatgptPlanType === 'string' ? { chatgptPlanType: value.chatgptPlanType } : {}) };
}
