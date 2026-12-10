package l0

// PlanSchemaInstructions returns the kept JSON plan schema instructions.
func PlanSchemaInstructions() string {
	return "" +
		"You are in the PLANNING phase. Your task is to create a structured plan, not to " +
		"code.\nDo NOT make code changes \u2014 you only have read-only access to the codebase." +
		"\nOutput a JSON plan describing what changes are needed. The execution phase will" +
		" apply the changes later.\n\nYour response in the <content> section MUST be a vali" +
		"d JSON object matching this schema:\n{\n  \"title\": optional(string),\n  \"subject\": " +
		"optional(string),\n  \"description\": string,\n  \"steps\": optional(Array<{\n  \"step\":" +
		" number,\n  \"title\": string,\n  \"description\": string,\n  \"actions\": optional(Array" +
		"<{\n  \"tool\": string,\n  \"params\": unknown,\n  \"description\": optional(string)\n}>)," +
		"\n  \"successCriteria\": optional(Array<string>),\n  \"dependencies\": optional(Array<" +
		"unknown>),\n  \"rollback\": optional(string)\n}>),\n  \"estimatedDuration\": optional(s" +
		"tring),\n  \"risks\": optional(Array<string>),\n  \"analysis\": optional({\n  \"totalFil" +
		"es\": optional(number),\n  \"linesOfCode\": optional(number),\n  \"mainLanguage\": opti" +
		"onal(string),\n  \"framework\": optional(string),\n  \"directoryStructure\": optional(" +
		"string),\n  \"modules\": optional(Array<{\n  \"name\": string,\n  \"purpose\": string,\n  " +
		"\"exports\": Array<string>,\n  \"dependencies\": Array<string>\n}>),\n  \"components\": o" +
		"ptional(Array<{\n  \"name\": string,\n  \"location\": string,\n  \"purpose\": string,\n  \"" +
		"api\": optional(string),\n  \"dependencies\": optional(Array<string>),\n  \"usedBy\": o" +
		"ptional(Array<string>)\n}>),\n  \"patterns\": optional(Array<{\n  \"pattern\": string,\n" +
		"  \"location\": string,\n  \"usage\": string\n}>),\n  \"types\": optional(string),\n  \"ent" +
		"ryPoints\": optional(Array<string>),\n  \"metrics\": optional(Array<{\n  \"metric\": st" +
		"ring,\n  \"value\": unknown,\n  \"assessment\": string\n}>),\n  \"recommendations\": optio" +
		"nal(Array<string>)\n}),\n  \"security\": optional({\n  \"executiveSummary\": optional(s" +
		"tring),\n  \"findings\": optional(Array<{\n  \"title\": string,\n  \"severity\": enum(CRI" +
		"TICAL | HIGH | MEDIUM | LOW | INFO),\n  \"location\": string,\n  \"description\": stri" +
		"ng,\n  \"impact\": string,\n  \"remediation\": string,\n  \"codeExample\": optional(strin" +
		"g)\n}>),\n  \"recommendations\": optional(Array<string>),\n  \"compliance\": optional(A" +
		"rray<string>)\n}),\n  \"qa\": optional({\n  \"testSummary\": optional(Array<{\n  \"catego" +
		"ry\": string,\n  \"planned\": number,\n  \"executed\": number,\n  \"passed\": number,\n  \"f" +
		"ailed\": number\n}>),\n  \"coverage\": optional({\n  \"unit\": optional(Array<{\n  \"scena" +
		"rio\": string,\n  \"setup\": string,\n  \"steps\": Array<string>,\n  \"expectedResult\": s" +
		"tring,\n  \"status\": enum(PASS | FAIL),\n  \"notes\": optional(string)\n}>),\n  \"integr" +
		"ation\": optional(Array<{\n  \"scenario\": string,\n  \"setup\": string,\n  \"steps\": Arr" +
		"ay<string>,\n  \"expectedResult\": string,\n  \"status\": enum(PASS | FAIL),\n  \"notes\"" +
		": optional(string)\n}>),\n  \"e2e\": optional(Array<unknown>)\n}),\n  \"issues\": option" +
		"al(Array<{\n  \"title\": string,\n  \"severity\": enum(Critical | High | Medium | Low)" +
		",\n  \"component\": string,\n  \"stepsToReproduce\": Array<string>,\n  \"description\": o" +
		"ptional(string)\n}>)\n}),\n  \"performance\": optional({\n  \"executiveSummary\": option" +
		"al(string),\n  \"findings\": optional(Array<{\n  \"title\": string,\n  \"impact\": enum(H" +
		"IGH | MEDIUM | LOW),\n  \"category\": enum(Algorithm | Database | Memory | IO | Con" +
		"currency),\n  \"location\": string,\n  \"currentBehavior\": string,\n  \"expectedImprove" +
		"ment\": string,\n  \"recommendation\": string,\n  \"codeExample\": optional(string)\n}>)" +
		",\n  \"priorities\": optional(Array<string>),\n  \"scalability\": optional({\n  \"curren" +
		"tCapacity\": string,\n  \"bottleneckPoints\": Array<string>,\n  \"scalingStrategy\": st" +
		"ring\n})\n})\n}\n\nCommon Requirements:\n- \"title\": string (1-200 chars, the plan name" +
		")\n- \"description\": string\n- \"steps\": array of objects (if this is an execution p" +
		"lan)\n- \"steps[].actions[].tool\" must be exactly one of these execution tool name" +
		"s: read_file, write_file, list_directory, search_files, create_directory, run_co" +
		"mmand, fetch_url, search_text, move_file, copy_file, delete_file, git_info, run_" +
		"deno_task, patch_file, query_relationships, find_dependents, query_symbols, get_" +
		"module_dependencies, remember_fact, search_memory.\n  Choose the tool by what it " +
		"does. Do not invent a tool name.\n- Planning-time tools have their own permission" +
		"s. The following execution-action contracts do not grant or remove planning-time" +
		" access.\n- run_command: Execute one allowed command such as pwd, ls, git, grep, " +
		"or exactl with validated arguments. Shell operators, scripts, deno, npm, and nod" +
		"e are not supported. Use run_deno_task for its supported Deno tasks; report othe" +
		"r test commands as unavailable. Returns data.output and data.exitCode.\n- run_com" +
		"mand parameters: {\"type\":\"object\",\"properties\":{\"command\":{\"type\":\"string\",\"desc" +
		"ription\":\"Command to execute (must be whitelisted)\"},\"cwd\":{\"type\":\"string\",\"des" +
		"cription\":\"Working directory within an authorized root\"},\"args\":{\"type\":\"array\"," +
		"\"items\":{\"type\":\"string\"},\"description\":\"Command arguments\"}},\"required\":[\"comma" +
		"nd\"]}\n- patch_file parameters: {\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"st" +
		"ring\",\"description\":\"Path to file to patch\"},\"search\":{\"type\":\"string\",\"descript" +
		"ion\":\"Exact string to find in the file (including whitespace/indentation). Must " +
		"match exactly once.\"},\"replace\":{\"type\":\"string\",\"description\":\"Replacement stri" +
		"ng. Use empty string to delete the matched section.\"}},\"required\":[\"path\",\"searc" +
		"h\",\"replace\"]}\n- analysis, security, qa, performance: objects (if this is an ana" +
		"lysis report)\n\nEnsure you use valid JSON syntax (no trailing commas, double quot" +
		"es for keys).\nThe first character after <content> MUST be {. Do NOT write any pr" +
		"ose, explanation, or markdown before or after the JSON object.\nDo NOT wrap the J" +
		"SON in a markdown code fence (no ```json or ``` lines) \u2014 the text between\n<conte" +
		"nt> and </content> is parsed as JSON exactly as written; a fence line is not val" +
		"id JSON\nand will fail parsing even when the JSON itself is correct."
}
