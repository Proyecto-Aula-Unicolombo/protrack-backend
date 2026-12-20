package users

import (
    "protrack-backend/internal/app/domain/entities"
    "protrack-backend/internal/app/domain/ports/repository"
)

type ListUsers struct {
    repo repository.UserRepository
}

func NewListUsers(repo repository.UserRepository) *ListUsers {
    return &ListUsers{repo: repo}
}

func (uc *ListUsers) Execute() ([]*entities.User, error) {
    users, err := uc.repo.GetAllUsers()
    if err != nil {
        return nil, err
    }
    
    for _, user := range users {
        user.Password = ""
    }
    
    return users, nil
}