"""prof.py <job log> <out prefix>: write the profiles of profile.sh to files"""
import base64, re, sys
for i, (b, d) in enumerate(re.findall(r"^PROF-(\S+)\n(.*)\n", open(sys.argv[1]).read(), re.M)): open(f"{sys.argv[2]}.{b}.pb", "wb").write(base64.b64decode(d))
