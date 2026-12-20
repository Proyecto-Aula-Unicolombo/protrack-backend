package vehicles

import (
	"context"
	"errors"
	"protrack-backend/internal/app/domain/ports/repository"
)

var ErrVehicleInActiveOrder = errors.New("no se pueden modificar campos críticos de un vehículo con órdenes activas")

type UpdateVehicleUseCase struct {
	repo repository.VehicleRepository
}

func NewUpdateVehicleUseCase(repo repository.VehicleRepository) *UpdateVehicleUseCase {
	return &UpdateVehicleUseCase{repo: repo}
}

type UpdateVehicleInput struct {
	ID          uint
	Plate       string
	Brand       string
	Model       string
	Color       string
	VehicleType string
}

func (uc *UpdateVehicleUseCase) Execute(ctx context.Context, input UpdateVehicleInput) error {
	if input.ID == 0 {
		return ErrInvalidID
	}

	existingVehicle, err := uc.repo.GetByID(ctx, input.ID)
	if err != nil {
		return ErrVehicleNotFound
	}

	// RN-25: No modificar placa ni tipo de vehículo si está vinculado a una orden activa
	changingCritical := (input.Plate != "" && input.Plate != existingVehicle.Plate) ||
		(input.VehicleType != "" && input.VehicleType != existingVehicle.VehicleType)
	if changingCritical {
		hasActive, err := uc.repo.HasActiveVehicleInOrder(ctx, input.ID)
		if err != nil {
			return err
		}
		if hasActive {
			return ErrVehicleInActiveOrder
		}
	}

	if input.Plate != "" {
		existingVehicle.Plate = input.Plate
	}
	if input.Brand != "" {
		existingVehicle.Brand = input.Brand
	}
	if input.Model != "" {
		existingVehicle.Model = input.Model
	}
	if input.Color != "" {
		existingVehicle.Color = input.Color
	}
	if input.VehicleType != "" {
		existingVehicle.VehicleType = input.VehicleType
	}

	return uc.repo.UpdateVehicle(existingVehicle)
}
