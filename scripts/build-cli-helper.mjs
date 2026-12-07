// Builds liubai-cli.exe, the console program through which Codex runs Liubai
// on Windows (cmd/liubai-cli), for both Windows architectures, into
// resources/windows-<arch>/: MyGo ships what is there beside Liubai.exe.
// .gitignore keeps these builds out of the repository, and so out of
// vcs.modified. Run it before go tool mygo build (docs/RELEASING.md).
import {execFileSync} from 'node:child_process';
import {mkdirSync,statSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
process.chdir(fileURLToPath(new URL('..',import.meta.url)));
for(const arch of ['amd64','arm64']){
 const dir=`resources/windows-${arch}`,out=`${dir}/liubai-cli.exe`;
 mkdirSync(dir,{recursive:true});
 // A console program, never -H=windowsgui: PowerShell waits only for those.
 execFileSync('go',['build','-trimpath','-ldflags=-s -w','-o',out,'./cmd/liubai-cli'],{stdio:'inherit',env:{...process.env,GOOS:'windows',GOARCH:arch,CGO_ENABLED:'0'}});
 console.log(`${out}: ${statSync(out).size} bytes`);
}
