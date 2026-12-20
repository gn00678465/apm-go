import yaml, json
long = "word " * 20
vals = ["a\tb", "line\u2028two", " lead", "it's", "'quoted'", "null", "tab\t" + long, "x\x85y", "Ship \U0001F680", "a" * 85 + " b", "k: v", "#tag", "a #b", "a: b c", "- x"]
for v in vals:
    print(json.dumps([v, yaml.safe_dump({"k": v}, default_flow_style=False, sort_keys=False, allow_unicode=True)]))
