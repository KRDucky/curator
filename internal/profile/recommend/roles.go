package recommend

// Stable upstream identities, verified against TRaSH b839273 and Dictionarry
// 7f8638a. An empty ID means that guide has no verified equivalent.
type roleIDs struct{ sonarr, radarr, dictionarry string }

var roles = map[string]roleIDs{
	"sdr":        {"2016d1676f5ee13a5b7257ff86ac9a93", "9c38ebb7384dada637be8899efa68e6f", "SDR"},
	"sdr-nonweb": {"83304f261cf516bb208c18c54c0adf97", "25c12f78430a3a23413652cbd1d48d77", ""},
	"av1":        {"15a05bc7c1a36e2b57fd628f8977e2fc", "cae4ca30163749b891686f95532519bd", "AV1"},
	"dv":         {"7c3a61a9c6cb04f52f1544be6d44a026", "b337d6812e06c200ec9a2d3cfa9d20a7", "Dolby Vision"},
	"dv-only":    {"9b27ab6498ec0f31a3353992e19434ca", "923b6abef9b17f937fab56cfcf89e1f1", "Dolby Vision (Without Fallback)"},
	"hdr":        {"505d871304820ba7106b693be6fe4a9e", "493b6d1dbec3c3364c59d7607f7e3405", "HDR"},
	"hdr10plus":  {"0c4b99df9206d2cfac3c05ab897dd62a", "caa37d0df9c348912df1fb1d88f9273a", "HDR10+"},
	"dual":       {"418f50b10f1907201b6cfdf881f467b7", "4a3b087eea2ce012fcc1ce319259a3be", "Dual Audio"},
	"dub":        {"9c14d194486c4014d422adc64092d794", "b23eae459cc960816f2d6ba84af45055", "DUBBED"},
	"raw":        {"b4a1b3d705159cdca36d71e57ca86871", "06b6542a47037d1e33b15aa3677c2365", ""},
	"fansub":     {"84f0acbda9c0c9de783894fb66df25aa", "02e48d30a176c91baf9e15de05e5dc6a", ""},
	"hevc":       {"c9eafd50846d299b862ca9bb6ea91950", "9170d55c319f4fe40da8711ba9d8050d", ""},
	"h264":       {"cddfb4e32db826151d97352b8e37c648", "2899d84dc9372de3408e6d8cc18e9666", ""},
	"atmos":      {"0d7824bb924701997f874e7ff7d4844a", "496f355514737f7d83bf7aa4d24f8169", "Atmos"},
	"atmos-dd":   {"4232a509ce60c4e208d13825b7c06264", "1af239278386be2919e1bcee0bde047e", "Dolby Atmos"},
	"dtsx":       {"9d00418ba386a083fbf4d58235fc37ef", "2f22d89048b01681dde8afe203bf2e95", "DTS-X"},
	"truehd":     {"1808e4b9cee74e064dfae3f1db99dbfe", "3cafb66171b47f226146a0770576870f", "TrueHD"},
	"dtshd":      {"c429417a57ea8c41d57e6990a8b0033f", "dcf3ec6938fa32445f590a4da84256cd", "DTS-HD MA"},
	"flac":       {"851bd64e04c9374c51102be3dd9ae4cc", "a570d4a0e56a2874b64e5bfa55202a1b", "FLAC"},
}
