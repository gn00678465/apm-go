package deploy

func ConvertClaudeRule(content []byte) ([]byte, error) {
	return convertToClaudeRules(oracleText(content))
}

func ConvertAntigravityRule(content []byte) ([]byte, error) {
	return convertToAntigravityRules(oracleText(content))
}
