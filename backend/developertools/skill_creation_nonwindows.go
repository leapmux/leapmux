//go:build !windows

package developertools

func nativeSkillCreationProfile(string) (skillCreationProfile, error) {
	return skillCreationProfile{}, ErrReviewChanged
}
