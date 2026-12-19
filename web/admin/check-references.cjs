'use strict';
// Next checks TypeScript, but a missing JS identifier may only throw when a tab
// is opened. Check unbound references without imposing TS types on JS props.
const ts = require('typescript');
const config = ts.readConfigFile(__dirname + '/tsconfig.json', ts.sys.readFile);
if (config.error) throw Error(ts.flattenDiagnosticMessageText(config.error.messageText, '\n'));
const { fileNames, options } = ts.parseJsonConfigFileContent(
  { ...config.config, include: ['app/**/*', 'components/**/*', 'lib/**/*'] },
  ts.sys,
  __dirname,
  { checkJs: true, noEmit: true, incremental: false },
);
const program = ts.createProgram(fileNames, options);
// Missing name, suggested spelling, missing shorthand property, implicit UMD global.
const unbound = new Set([2304, 2552, 18004, 2686]);
const errors = program.getSemanticDiagnostics().filter((d) => unbound.has(d.code));
if (!fileNames.some((file) => file.endsWith('.cjs'))) throw Error('Missing CommonJS input');
if (errors.length) {
  console.error(ts.formatDiagnostics(errors, {
    getCanonicalFileName: (file) => file,
    getCurrentDirectory: () => __dirname,
    getNewLine: () => '\n',
  }));
  process.exitCode = 1;
}
