import sys
variant=sys.argv[1]; root=sys.argv[2]
def sub(f,a,b):
    p=f"{root}/{f}"; s=open(p).read(); assert s.count(a)==1,(f,a,s.count(a)); open(p,'w').write(s.replace(a,b))
LOG='if (FILE* lg = fopen("/tmp/nofollow.log", "ae")) { fprintf(lg, %s); fclose(lg); }'
A='''  if (int e = at_path_str(dirfd, gpth, follow, host_path, nullptr, nullptr, no_links_anywhere)) {
'''
S='''        if (int e = path::resolve(gpth, !(oflag & (d::O_NOFOLLOW_ | d::O_SYMLINK_)), hp, nullptr,
                                  nullptr, (oflag & d::O_NOFOLLOW_ANY_) != 0))
          fail_setup(e);
'''
H='''        if (nfd < 0) fail_setup(d::err(errno));
'''
if variant=='open-as-before':
    sub('kernel/bsd.cpp',A,A.replace('no_links_anywhere','false'))
else:
    sub('kernel/bsd.cpp',A,A+'    if (no_links_anywhere) '+LOG%'"open pid %d %s flags %#x: err %d\\n", (int)getpid(), gpth, dflags, e'+'\n')
log1=LOG%'"spawn open pid %d %s flags %#x fd %d: resolve err %d\\n", (int)getpid(), gpth, oflag, fd, e'
log2=LOG%'"spawn open pid %d %s (host %s) flags %#x fd %d: host open err %d\\n", (int)getpid(), gpth, hp, oflag, fd, errno'
if variant=='spawn-as-before':
    sub('kernel/proc.cpp',S,S.replace('          fail_setup(e);\n','          { '+log1+' break; }\n'))
    sub('kernel/proc.cpp',H,'        if (nfd < 0) { '+log2+' break; }\n')
else:
    sub('kernel/proc.cpp',S,S.replace('          fail_setup(e);\n','          { '+log1+' fail_setup(e); }\n'))
    sub('kernel/proc.cpp',H,'        if (nfd < 0) { const int was = errno; '+log2+' fail_setup(d::err(was)); }\n')
