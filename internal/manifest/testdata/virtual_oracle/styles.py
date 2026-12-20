import yaml, json
long = "word " * 20
vals = ["a\tb", "line\u2028two", " lead", "it's", "'quoted'", "null", "tab\t" + long, "x\x85y", "Ship \U0001F680", "a" * 85 + " b", "k: v", "#tag", "a #b", "a: b c", "- x"]
tails = ["\tb", "\t b", "\t\tb c", "\x01b", "\x7f b", "\\\"\tq r", "\t\u00e9 b", "\t\U0001F680 b", "\t\u4e2d b", "\t" * 12 + "b"]
for n in range(70, 82):
    for tail in tails:
        vals.append("a" * n + tail)
words = "word " * 18
for i in range(66, 84):
    vals.append(words[:i] + "\t" + words[i:])
for v in vals:
    print(json.dumps([v, yaml.safe_dump({"k": v}, default_flow_style=False, sort_keys=False, allow_unicode=True)]))
