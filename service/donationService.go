package service

import (
	"database/sql"
	"errors"
	"lunchorder/models"
	"lunchorder/repository"
)

var ErrDonationNotFound = errors.New("donation not found")

type DonationService struct {
	donationRepository *repository.DonationRepository
	mealRepository     *repository.MealRepository
	userRepository     *repository.UserRepository
}

var donationService *DonationService

func NewDonationService(
	donationRepository *repository.DonationRepository,
	mealRepository *repository.MealRepository,
	userRepository *repository.UserRepository) *DonationService {

	return &DonationService{
		donationRepository: donationRepository,
		mealRepository:     mealRepository,
		userRepository:     userRepository,
	}
}

func (service *DonationService) CreateDonation(donorID uint, donationRequest *models.DonationRequest) error {
	donation := repository.Donation{
		DonorID: donorID,
		MealID:  donationRequest.MealID,
	}

	return service.donationRepository.CreateDonation(&donation)
}

func (service *DonationService) ClaimDonation(recipientID uint, donationClaim *models.RecipientRequest) error {
	success, err := service.donationRepository.ClaimDonation(donationClaim.DonationID, recipientID)
	if err != nil {
		return err
	}

	if !success {
		return ErrDonationNotFound
	}

	return nil
}

func (service *DonationService) GetUnclaimedDonationsByDate(today string) ([]models.UnclaimedDonationResponse, error) {
	var results []models.UnclaimedDonationResponse

	unclaimedDonations, err := service.donationRepository.GetUnclaimedDonationsByDate(today)

	for _, donation := range unclaimedDonations {
		results = append(results, models.UnclaimedDonationResponse{
			ID:          donation.ID,
			Description: donation.Meal.Description,
			DonorName:   donation.Donor.Name,
		})
	}

	return results, err
}

func (service *DonationService) GetDonationsSummaryByDate(date string) ([]models.DonationClaimSummaryResponse, error) {
	var donationClaimSummaries []models.DonationClaimSummaryResponse

	donations, err := service.donationRepository.GetDonationsSummaryByDate(date)

	if err != nil {
		return nil, err
	}

	for _, donation := range *donations {
		donationClaimSummaries = append(donationClaimSummaries, models.DonationClaimSummaryResponse{
			Claimed:       donation.Recipient.ID != 0,
			Description:   donation.Meal.Description,
			DonorName:     donation.Donor.Name,
			RecipientName: donation.Recipient.Name,
		})
	}

	return donationClaimSummaries, nil
}

func (service *DonationService) GetDonationClaimByRecipientID(recipientID uint) (models.ClaimedDonationResponse, error) {
	donation, err := service.donationRepository.GetDonationClaimByRecipientID(recipientID)

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return models.ClaimedDonationResponse{}, err
	}

	if errors.Is(err, sql.ErrNoRows) {
		return models.ClaimedDonationResponse{}, nil
	}

	return models.ClaimedDonationResponse{
		UnclaimedDonationResponse: models.UnclaimedDonationResponse{
			ID:          donation.ID,
			DonorName:   donation.Donor.Name,
			Description: donation.Meal.Description,
		},
	}, nil
}

