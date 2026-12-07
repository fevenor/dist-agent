import { z } from 'zod';
import { createTypertRemoteInfo } from '@deepseek-ai/dsh-typert-protocol/remote-info';
const string = () => z.string();
const parameter = name => { const codec = { mode: 'strict', typeSymbol: `dsh-dist-agent#${name}`, create: string, jsonSchema: { type: 'string' } }; return { name, source: 'json', codec, strictCodec: codec }; };
export const remoteInfo = createTypertRemoteInfo({
  package: 'dsh-dist-agent',
  methods: Object.fromEntries([
    ['state', ['query']], ['action', ['name', 'body']], ['logs', ['dispatchId']],
  ].map(([name, args]) => [`distAgent/${name}`, {
    service: 'distAgent', description: '本机 dist-agent HTTP 桥接', invocation: { kind: 'direct' },
    parameters: args.map(parameter),
    result: { mode: 'strict', typeSymbol: `dsh-dist-agent#${name}:result`, create: string, jsonSchema: { type: 'string' } },
  }])),
}, z);
export default remoteInfo;
